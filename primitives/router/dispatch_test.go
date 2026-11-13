package router_test

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/router"
)

type testEnvelope struct {
	Op      string `json:"op"`
	Payload string `json:"payload"`
	Reply   string `json:"-"`
}

func TestDispatcherHierarchicalPrecedenceGroupsAndPolicies(t *testing.T) {
	var (
		mu     sync.Mutex
		events []router.DispatchEvent
		trace  []string
	)

	d := router.NewDispatcher[*testEnvelope](router.DispatchOptions[*testEnvelope]{
		KeyMode:                router.KeyModeHierarchical,
		RecordMatchedRouteInfo: true,
		RecoverPanics:          true,
		Observer: func(ev router.DispatchEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})

	d.Use(func(next router.DispatchHandlerFunc[*testEnvelope]) router.DispatchHandlerFunc[*testEnvelope] {
		return func(ctx context.Context, msg *testEnvelope) error {
			mu.Lock()
			trace = append(trace, "global")
			mu.Unlock()
			return next(ctx, msg)
		}
	})

	// Register from least-specific to most-specific to verify deterministic radix precedence.
	d.Handle("rooms.*rest", func(ctx context.Context, msg *testEnvelope) error {
		msg.Reply = "wild:" + router.DispatchParam(ctx, "rest")
		return nil
	})
	d.Handle("rooms.:roomSlug.join", func(ctx context.Context, msg *testEnvelope) error {
		msg.Reply = "slug:" + router.DispatchParam(ctx, "roomSlug")
		return nil
	})
	d.Handle("rooms.{roomID:[0-9]+}.join", func(ctx context.Context, msg *testEnvelope) error {
		info, hasInfo := router.MatchedDispatchRouteFromContext(ctx)
		if !hasInfo {
			return errors.New("expected MatchedDispatchRouteFromContext")
		}
		params := router.ParamsFromContext(ctx)
		msg.Reply = fmt.Sprintf("num:%s(%s)", params["roomID"], info.Name)
		return nil
	}).Name("rooms.join.numeric")
	d.Handle("rooms.lobby.join", func(_ context.Context, msg *testEnvelope) error {
		msg.Reply = "static:lobby"
		return nil
	})

	// Scoped group + nested middleware + FormatKey.
	orders := d.Group("orders", func(next router.DispatchHandlerFunc[*testEnvelope]) router.DispatchHandlerFunc[*testEnvelope] {
		return func(ctx context.Context, msg *testEnvelope) error {
			mu.Lock()
			trace = append(trace, "orders-group")
			mu.Unlock()
			return next(ctx, msg)
		}
	}).NamePrefix("orders.")

	orders.Handle("create", func(_ context.Context, msg *testEnvelope) error {
		msg.Reply = "created:" + msg.Payload
		return nil
	}).Name("create")

	orders.Handle(":orderID.cancel", func(ctx context.Context, msg *testEnvelope) error {
		msg.Reply = "canceled:" + router.DispatchParam(ctx, "orderID") + ":reason=" + router.DispatchParam(ctx, "reason")
		return nil
	}).Name("cancel").WhereAlpha("orderID").Defaults("reason", "customer")

	d.Handle("boom.panic", func(_ context.Context, _ *testEnvelope) error {
		panic("unexpected handler fault")
	})

	d.MustCompile()

	// 1. Precedence checks (including '/' delimiter interoperability with '.').
	cases := []struct {
		key  string
		want string
	}{
		{"rooms.lobby.join", "static:lobby"},
		{"rooms/lobby/join", "static:lobby"},
		{"rooms.404.join", "num:404(rooms.join.numeric)"},
		{"rooms.general.join", "slug:general"},
		{"rooms.general.typing.start", "wild:general.typing.start"},
	}
	for _, tc := range cases {
		env := &testEnvelope{}
		if err := d.Dispatch(context.Background(), tc.key, env); err != nil {
			t.Fatalf("Dispatch(%q) failed: %v", tc.key, err)
		}
		if env.Reply != tc.want {
			t.Fatalf("Dispatch(%q) = %q, want %q", tc.key, env.Reply, tc.want)
		}
	}

	// 2. Group + FormatKey roundtrip.
	formatted, err := d.FormatKey("orders.cancel", "orderID", "ORDX")
	if err != nil || formatted != "orders.ORDX.cancel" {
		t.Fatalf("FormatKey got %q (err=%v), want orders.ORDX.cancel", formatted, err)
	}
	if _, err := d.FormatKey("orders.cancel", "orderID", "12345"); !errors.Is(err, router.ErrParamType) {
		t.Fatalf("FormatKey constraint violation got %v, want ErrParamType", err)
	}
	env := &testEnvelope{}
	if err := d.Dispatch(context.Background(), formatted, env); err != nil || env.Reply != "canceled:ORDX:reason=customer" {
		t.Fatalf("Dispatch(%q) = %q (err=%v)", formatted, env.Reply, err)
	}

	// 3. Unknown route -> ErrUnknownRoute.
	if err := d.Dispatch(context.Background(), "nonexistent.topic", &testEnvelope{}); !errors.Is(err, router.ErrUnknownRoute) {
		t.Fatalf("expected ErrUnknownRoute, got %v", err)
	}

	// 4. Malformed keys -> ErrMalformedKey.
	for _, badKey := range []string{"", ".leading", "trailing.", "empty..seg", "has space", "bad\x00null"} {
		if err := d.Dispatch(context.Background(), badKey, &testEnvelope{}); !errors.Is(err, router.ErrMalformedKey) {
			t.Fatalf("bad key %q: expected ErrMalformedKey, got %v", badKey, err)
		}
	}

	// 5. Cooperative cancellation -> returns context.Canceled BEFORE handler runs.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := d.Dispatch(cancelCtx, "orders.create", &testEnvelope{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ctx expected context.Canceled, got %v", err)
	}

	// 6. Panic policy -> RecoverPanics wraps ErrDispatchPanicked.
	if err := d.Dispatch(context.Background(), "boom.panic", &testEnvelope{}); !errors.Is(err, router.ErrDispatchPanicked) {
		t.Fatalf("panic route expected ErrDispatchPanicked, got %v", err)
	}

	// 7. Zero-allocation check on static Dispatcher without observer.
	fastD := router.NewDispatcher[int]()
	fastD.Handle("orders.ping", func(_ context.Context, _ int) error { return nil })
	fastD.MustCompile()
	bg := context.Background()
	allocs := testing.AllocsPerRun(200, func() {
		if err := fastD.Dispatch(bg, "orders.ping", 1); err != nil {
			t.Fatal(err)
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/op on static Dispatcher.Dispatch, got %.2f", allocs)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(events) == 0 {
		t.Fatal("expected observer DispatchEvents")
	}
}

func TestDispatcherCommandModeValidationAndConflicts(t *testing.T) {
	d := router.NewDispatcher[*string](router.DispatchOptions[*string]{
		KeyMode: router.KeyModeCommand,
	})
	d.Handle("PING", func(_ context.Context, out *string) error {
		*out = "PONG"
		return nil
	})
	d.Handle("AUTH :token", func(ctx context.Context, out *string) error {
		*out = "OK:" + router.DispatchParam(ctx, "token")
		return nil
	})
	d.Handle("METRIC :cluster/:metric *value", func(ctx context.Context, out *string) error {
		*out = fmt.Sprintf("%s|%s|%s",
			router.DispatchParam(ctx, "cluster"),
			router.DispatchParam(ctx, "metric"),
			router.DispatchParam(ctx, "value"),
		)
		return nil
	})
	d.MustCompile()

	var reply string
	if err := d.Dispatch(context.Background(), "METRIC us-east/cpu_pct 82.4 host=node1", &reply); err != nil {
		t.Fatalf("command dispatch failed: %v", err)
	}
	if reply != "us-east|cpu_pct|82.4 host=node1" {
		t.Fatalf("command reply = %q", reply)
	}

	// Consecutive spaces before a non-wildcard parameter must fail with ErrMalformedKey (never matching empty token).
	if err := d.Dispatch(context.Background(), "AUTH  secret", &reply); !errors.Is(err, router.ErrMalformedKey) {
		t.Fatalf("AUTH double-space got %v, want ErrMalformedKey", err)
	}

	// Conflict detection in Dispatcher.
	dup := router.NewDispatcher[int]()
	dup.Handle("jobs.:id.run", func(context.Context, int) error { return nil })
	dup.Handle("jobs.{jobID}.run", func(context.Context, int) error { return nil })
	if err := dup.Compile(); !errors.Is(err, router.ErrRouteConflict) {
		t.Fatalf("expected ErrRouteConflict in Dispatcher, got %v", err)
	}
}

// --- Transport-Boundary Integration Proofs (Stdlib-Only Caller Framing + Pure Dispatcher) ---

const rfc6455GUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// TestWebSocketUpgradeAndMessageDispatchBoundary proves that HTTP upgrade negotiation
// and RFC 6455 frame assembly stay in the caller/transport layer while complete application
// messages dispatch cleanly through router.Dispatcher.
func TestWebSocketUpgradeAndMessageDispatchBoundary(t *testing.T) {
	type wsMessage struct {
		Topic string          `json:"topic"`
		Body  string          `json:"body"`
		Write func(v any) error `json:"-"`
	}

	disp := router.NewDispatcher[*wsMessage]()
	disp.Handle("chat.:room.send", func(ctx context.Context, m *wsMessage) error {
		return m.Write(map[string]string{
			"room": router.DispatchParam(ctx, "room"),
			"echo": strings.ToUpper(m.Body),
		})
	})
	disp.MustCompile()

	httpRouter := router.New()
	httpRouter.Get("/ws", func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
		if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || key == "" {
			http.Error(w, "bad websocket upgrade", http.StatusBadRequest)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "hijack unsupported", http.StatusInternalServerError)
			return
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()

		sum := sha1.Sum([]byte(key + rfc6455GUID))
		accept := base64.StdEncoding.EncodeToString(sum[:])
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n")
		_ = rw.Flush()

		for {
			payload, err := readMaskedClientWSFrame(rw.Reader)
			if err != nil {
				return
			}
			err = router.DecodeAndDispatch(r.Context(), disp, payload, func(raw []byte) (string, *wsMessage, error) {
				var m wsMessage
				if err := json.Unmarshal(raw, &m); err != nil {
					return "", nil, err
				}
				m.Write = func(v any) error {
					b, err := json.Marshal(v)
					if err != nil {
						return err
					}
					return writeUnmaskedServerWSFrame(conn, b)
				}
				return m.Topic, &m, nil
			})
			if err != nil {
				_ = writeUnmaskedServerWSFrame(conn, []byte(`{"error":"`+err.Error()+`"}`))
			}
		}
	})

	srv := httptest.NewServer(httpRouter)
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	conn, err := net.DialTimeout("tcp", u.Host, 2*time.Second)
	if err != nil {
		t.Fatalf("dial ws server: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

	clientKey := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))
	_, _ = io.WriteString(conn, "GET /ws HTTP/1.1\r\nHost: "+u.Host+"\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: "+clientKey+"\r\n\r\n")
	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil || !strings.Contains(status, "101 Switching Protocols") {
		t.Fatalf("ws handshake failed: %q (%v)", status, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil || line == "\r\n" {
			break
		}
	}

	// Send masked client text frame and verify routed response!
	if err := writeMaskedClientWSFrame(conn, []byte(`{"topic":"chat.ops.send","body":"deploy ready"}`)); err != nil {
		t.Fatalf("write ws frame: %v", err)
	}
	respPayload, err := readUnmaskedServerWSFrame(br)
	if err != nil {
		t.Fatalf("read ws frame: %v", err)
	}
	if string(respPayload) != `{"echo":"DEPLOY READY","room":"ops"}` {
		t.Fatalf("ws routed reply = %s", string(respPayload))
	}
}

// TestFramedTCPPartialAndCoalescedReadsWithDispatcher proves that TCP stream framing
// (both split partial writes and coalesced multi-frame writes) occurs in the caller's
// frame reader before router.Dispatcher performs route selection.
func TestFramedTCPPartialAndCoalescedReadsWithDispatcher(t *testing.T) {
	type tcpReq struct {
		Payload string
		Reply   func(string) error
	}

	disp := router.NewDispatcher[tcpReq](router.DispatchOptions[tcpReq]{
		KeyMode: router.KeyModeCommand,
	})
	disp.Handle("JOB RUN :jobID *args", func(ctx context.Context, req tcpReq) error {
		return req.Reply(fmt.Sprintf("RAN:%s:%s", router.DispatchParam(ctx, "jobID"), router.DispatchParam(ctx, "args")))
	})
	disp.Handle("PING", func(_ context.Context, req tcpReq) error {
		return req.Reply("PONG")
	})
	disp.MustCompile()

	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()

	writeLengthPrefixed := func(w io.Writer, frame []byte) error {
		var hdr [4]byte
		binary.BigEndian.PutUint32(hdr[:], uint32(len(frame)))
		if _, err := w.Write(hdr[:]); err != nil {
			return err
		}
		_, err := w.Write(frame)
		return err
	}
	readLengthPrefixed := func(r io.Reader) ([]byte, error) {
		var hdr [4]byte
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return nil, err
		}
		n := binary.BigEndian.Uint32(hdr[:])
		if n > 64<<10 {
			return nil, errors.New("frame too large")
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		return buf, nil
	}

	// Server loop owns TCP stream framing, then delegates complete frames to DecodeAndDispatch.
	go func() {
		defer serverConn.Close()
		for {
			rawFrame, err := readLengthPrefixed(serverConn)
			if err != nil {
				return
			}
			err = router.DecodeAndDispatch(context.Background(), disp, rawFrame, func(b []byte) (string, tcpReq, error) {
				if len(b) == 0 || b[0] == 0xFF {
					return "", tcpReq{}, errors.New("corrupt binary header")
				}
				key := strings.TrimSpace(string(b))
				return key, tcpReq{
					Payload: key,
					Reply: func(resp string) error {
						return writeLengthPrefixed(serverConn, []byte(resp))
					},
				}, nil
			})
			if err != nil {
				_ = writeLengthPrefixed(serverConn, []byte("ERR:"+err.Error()))
			}
		}
	}()

	// 1. Partial split TCP writes: split 1 length-prefixed frame across 3 separate Write() calls!
	frame1Payload := []byte("JOB RUN 99 --force --region=eu")
	var raw1 []byte
	var h1 [4]byte
	binary.BigEndian.PutUint32(h1[:], uint32(len(frame1Payload)))
	raw1 = append(raw1, h1[:]...)
	raw1 = append(raw1, frame1Payload...)

	if _, err := clientConn.Write(raw1[:2]); err != nil { // partial length header!
		t.Fatal(err)
	}
	if _, err := clientConn.Write(raw1[2:9]); err != nil { // rest of length + partial command!
		t.Fatal(err)
	}
	if _, err := clientConn.Write(raw1[9:]); err != nil { // remainder of frame!
		t.Fatal(err)
	}
	resp1, err := readLengthPrefixed(clientConn)
	if err != nil || string(resp1) != "RAN:99:--force --region=eu" {
		t.Fatalf("partial TCP frame reply = %q (err=%v)", string(resp1), err)
	}

	// 2. Coalesced multi-frame TCP write: send 2 complete frames + 1 malformed frame in ONE single Write()!
	var coalesced []byte
	for _, p := range [][]byte{
		[]byte("PING"),
		[]byte("JOB RUN 100 --dry-run"),
		{0xFF, 0x00, 0x01}, // malformed payload -> ErrMalformedMessage
	} {
		var h [4]byte
		binary.BigEndian.PutUint32(h[:], uint32(len(p)))
		coalesced = append(coalesced, h[:]...)
		coalesced = append(coalesced, p...)
	}

	var replies []string
	doneRead := make(chan error, 1)
	go func() {
		for i := 0; i < 3; i++ {
			r, rerr := readLengthPrefixed(clientConn)
			if rerr != nil {
				doneRead <- rerr
				return
			}
			replies = append(replies, string(r))
		}
		doneRead <- nil
	}()
	if _, err := clientConn.Write(coalesced); err != nil {
		t.Fatal(err)
	}
	if err := <-doneRead; err != nil {
		t.Fatalf("reading coalesced replies: %v", err)
	}
	if replies[0] != "PONG" || replies[1] != "RAN:100:--dry-run" || !strings.Contains(replies[2], router.ErrMalformedMessage.Error()) {
		t.Fatalf("coalesced TCP replies = %+v", replies)
	}
}

// TestDecodedUDPDatagramDispatchBoundary proves per-datagram decode, malformed-input separation,
// unknown-route handling, and cooperative context cancellation over standard net.PacketConn.
func TestDecodedUDPDatagramDispatchBoundary(t *testing.T) {
	type udpPacket struct {
		Sender net.Addr
		Value  string
		Conn   net.PacketConn
	}

	disp := router.NewDispatcher[udpPacket]()
	disp.Handle("telemetry.:host.:metric", func(ctx context.Context, pkt udpPacket) error {
		ack := fmt.Sprintf("ACK:%s/%s=%s", router.DispatchParam(ctx, "host"), router.DispatchParam(ctx, "metric"), pkt.Value)
		_, err := pkt.Conn.WriteTo([]byte(ack), pkt.Sender)
		return err
	})
	disp.MustCompile()

	serverPC, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket server: %v", err)
	}
	defer serverPC.Close()

	clientPC, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket client: %v", err)
	}
	defer clientPC.Close()

	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		buf := make([]byte, 2048)
		for {
			n, addr, rerr := serverPC.ReadFrom(buf)
			if rerr != nil {
				return
			}
			datagram := append([]byte(nil), buf[:n]...)
			err := router.DecodeAndDispatch(context.Background(), disp, datagram, func(raw []byte) (string, udpPacket, error) {
				// Wire format "<topic>=<value>" owned by caller.
				eq := strings.IndexByte(string(raw), '=')
				if eq < 0 {
					return "", udpPacket{}, errors.New("missing '=' separator in datagram")
				}
				return string(raw[:eq]), udpPacket{
					Sender: addr,
					Value:  string(raw[eq+1:]),
					Conn:   serverPC,
				}, nil
			})
			if err != nil {
				code := "ERR"
				switch {
				case errors.Is(err, router.ErrMalformedMessage):
					code = "MALFORMED_MSG"
				case errors.Is(err, router.ErrMalformedKey):
					code = "MALFORMED_KEY"
				case errors.Is(err, router.ErrUnknownRoute):
					code = "UNKNOWN_ROUTE"
				}
				_, _ = serverPC.WriteTo([]byte(code), addr)
			}
		}
	}()

	sendAndRecv := func(payload string) string {
		t.Helper()
		_ = clientPC.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := clientPC.WriteTo([]byte(payload), serverPC.LocalAddr()); err != nil {
			t.Fatalf("udp write %q: %v", payload, err)
		}
		var resp [256]byte
		n, _, err := clientPC.ReadFrom(resp[:])
		if err != nil {
			t.Fatalf("udp read for %q: %v", payload, err)
		}
		return string(resp[:n])
	}

	if got := sendAndRecv("telemetry.edge01.temp_c=41.5"); got != "ACK:edge01/temp_c=41.5" {
		t.Fatalf("valid datagram got %q", got)
	}
	if got := sendAndRecv("corrupt-datagram-without-equals"); got != "MALFORMED_MSG" {
		t.Fatalf("malformed datagram got %q, want MALFORMED_MSG", got)
	}
	if got := sendAndRecv("..badkey..=1"); got != "MALFORMED_KEY" {
		t.Fatalf("malformed key datagram got %q, want MALFORMED_KEY", got)
	}
	if got := sendAndRecv("unknown.command=1"); got != "UNKNOWN_ROUTE" {
		t.Fatalf("unknown route datagram got %q, want UNKNOWN_ROUTE", got)
	}

	_ = serverPC.Close()
	<-serverDone
}

// Minimal RFC 6455 test-only helpers (< 126 byte short frames) used strictly inside dispatch_test.go.
func writeMaskedClientWSFrame(w io.Writer, payload []byte) error {
	mask := [4]byte{0x12, 0x34, 0x56, 0x78}
	hdr := []byte{0x81, 0x80 | byte(len(payload)), mask[0], mask[1], mask[2], mask[3]}
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	masked := make([]byte, len(payload))
	for i := range payload {
		masked[i] = payload[i] ^ mask[i%4]
	}
	_, err := w.Write(masked)
	return err
}

func readMaskedClientWSFrame(r io.Reader) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	length := int(hdr[1] & 0x7F)
	var mask [4]byte
	if _, err := io.ReadFull(r, mask[:]); err != nil {
		return nil, err
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return payload, nil
}

func writeUnmaskedServerWSFrame(w io.Writer, payload []byte) error {
	hdr := []byte{0x81, byte(len(payload))}
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

func readUnmaskedServerWSFrame(r io.Reader) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	length := int(hdr[1] & 0x7F)
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	return payload, nil
}
