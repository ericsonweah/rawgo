package quic

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestQUICVersion(t *testing.T) {
	if Version != "v0.3.0" {
		t.Fatalf("expected Version v0.3.0, got %q", Version)
	}
}

func TestRFC9000PathChallengeWireFramingAndAntiAmplificationLimit(t *testing.T) {
	tok1, err := GeneratePathChallengeToken()
	if err != nil {
		t.Fatalf("GeneratePathChallengeToken: %v", err)
	}
	tok2, err := GeneratePathChallengeToken()
	if err != nil {
		t.Fatalf("GeneratePathChallengeToken(2): %v", err)
	}
	if tok1 == tok2 {
		t.Fatalf("expected distinct random 8-byte tokens, got identical %x", tok1)
	}

	// Encode & decode PATH_CHALLENGE (0x1a) and PATH_RESPONSE (0x1b)
	var wire []byte
	wire = EncodeWireFrame(wire, WireFrame{Type: wireFramePathChallenge, PathData: tok1})
	wire = EncodeWireFrame(wire, WireFrame{Type: wireFramePathResponse, PathData: tok2})

	decoded, err := DecodeWireFrames(wire)
	if err != nil || len(decoded) != 2 {
		t.Fatalf("DecodeWireFrames failed: len=%d err=%v", len(decoded), err)
	}
	if decoded[0].Type != wireFramePathChallenge || decoded[0].PathData != tok1 {
		t.Fatalf("PATH_CHALLENGE round-trip mismatch: %+v", decoded[0])
	}
	if decoded[1].Type != wireFramePathResponse || decoded[1].PathData != tok2 {
		t.Fatalf("PATH_RESPONSE round-trip mismatch: %+v", decoded[1])
	}

	// Truncated PATH_CHALLENGE (< 8 bytes) must return ErrTruncatedPacket
	if _, err := DecodeWireFrames([]byte{0x1a, 1, 2, 3}); !errors.Is(err, ErrTruncatedPacket) {
		t.Fatalf("expected ErrTruncatedPacket on truncated PATH_CHALLENGE, got %v", err)
	}

	// Verify 3x anti-amplification limit on unvalidated peer address
	unvalAddr := &net.UDPAddr{IP: net.ParseIP("198.51.100.77"), Port: 54321}
	pm := NewPathValidationManager(unvalAddr, false)

	// Before receiving any bytes, sending even 1 byte must be blocked!
	if err := pm.ConsumeSendBudget(unvalAddr, 1); !errors.Is(err, ErrAntiAmplificationLimit) {
		t.Fatalf("expected ErrAntiAmplificationLimit with 0 bytes received, got %v", err)
	}

	// Receive 400 bytes -> budget is 3 * 400 = 1200 bytes
	pm.OnAuthenticatedDatagram(unvalAddr, 400)
	if err := pm.ConsumeSendBudget(unvalAddr, 800); err != nil {
		t.Fatalf("unexpected error within 3x budget (800/1200): %v", err)
	}
	if err := pm.ConsumeSendBudget(unvalAddr, 400); err != nil {
		t.Fatalf("unexpected error reaching exact 3x budget (1200/1200): %v", err)
	}
	if err := pm.ConsumeSendBudget(unvalAddr, 1); !errors.Is(err, ErrAntiAmplificationLimit) {
		t.Fatalf("expected ErrAntiAmplificationLimit exceeding 3x budget (1201/1200), got %v", err)
	}

	// Register challenge and test forged vs genuine PATH_RESPONSE
	pm.RegisterOutboundChallenge(unvalAddr, tok1, false)
	if pm.OnPathResponse(unvalAddr, tok2) {
		t.Fatalf("forged PATH_RESPONSE token must not validate path")
	}
	if pm.IsPathValidated(unvalAddr) {
		t.Fatalf("path must remain unvalidated after forged PATH_RESPONSE")
	}
	if !pm.OnPathResponse(unvalAddr, tok1) || !pm.IsPathValidated(unvalAddr) {
		t.Fatalf("matching PATH_RESPONSE must validate path")
	}

	// Once validated, 3x anti-amplification limit is lifted!
	if err := pm.ConsumeSendBudget(unvalAddr, 65535); err != nil {
		t.Fatalf("validated path must lift 3x send limit, got %v", err)
	}
}

func TestLiveUDPSocketMigrationMidStreamAndWebTransportSession(t *testing.T) {
	serverTLS, clientTLS := generateTestTLSCert(t)

	var serverObservedConn atomic.Pointer[Conn]
	mux := http.NewServeMux()
	mux.HandleFunc("/wt/migrate", func(w http.ResponseWriter, r *http.Request) {
		sess, err := UpgradeWebTransport(w, r)
		if err != nil {
			return
		}
		serverObservedConn.Store(sess.Conn())
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			// Echo full bidirectional stream that spans BEFORE and AFTER client UDP port migration!
			go func() {
				st, err := sess.AcceptStream(ctx)
				if err != nil {
					return
				}
				data, _ := io.ReadAll(st)
				_, _ = st.Write(append([]byte("migrated-echo:"), data...))
				_ = st.CloseWrite()
			}()

			// Echo WebTransport datagrams across migration
			for {
				dg, err := RecvWebTransportDatagram(ctx, sess)
				if err != nil {
					return
				}
				_ = SendWebTransportDatagram(sess, append([]byte("dg-ack:"), dg...))
			}
		}()
	})

	srvPC, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket: %v", err)
	}
	h3Srv := NewHTTP3Server(mux, serverTLS)
	if err := h3Srv.StartPacketConn(srvPC, true); err != nil {
		t.Fatalf("StartPacketConn: %v", err)
	}
	defer h3Srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	wtSess, err := DialWebTransport(ctx, "https://"+h3Srv.Addr().String()+"/wt/migrate", clientTLS)
	if err != nil {
		t.Fatalf("DialWebTransport: %v", err)
	}
	defer wtSess.Close()

	origLocalAddr := wtSess.Conn().LocalAddr().String()

	// Open a WebTransport bidirectional stream and write half of the payload on UDP port P1
	st, err := wtSess.OpenStream()
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	if _, err := st.Write([]byte("chunk-on-port-1|")); err != nil {
		t.Fatalf("Write before migration: %v", err)
	}

	// Send a pre-migration WebTransport datagram on port P1
	if err := wtSess.SendWebTransportDatagram([]byte("pre-mig")); err != nil {
		t.Fatalf("SendWebTransportDatagram(pre): %v", err)
	}
	preAck, err := wtSess.RecvWebTransportDatagram(ctx)
	if err != nil || string(preAck) != "dg-ack:pre-mig" {
		t.Fatalf("pre-migration datagram mismatch: %q err=%v", string(preAck), err)
	}

	// Bind a brand-new client UDP socket on port P2 and migrate the live connection mid-stream!
	newClientPC, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket(newClientPC): %v", err)
	}
	newExpectedAddr := newClientPC.LocalAddr().String()
	if newExpectedAddr == origLocalAddr {
		t.Fatalf("expected distinct client UDP port, got identical %s", newExpectedAddr)
	}

	if err := wtSess.MigrateClientAddress(ctx, newClientPC, true); err != nil {
		t.Fatalf("MigrateClientAddress failed: %v", err)
	}
	if gotAddr := wtSess.Conn().LocalAddr().String(); gotAddr != newExpectedAddr {
		t.Fatalf("expected migrated LocalAddr %s, got %s", newExpectedAddr, gotAddr)
	}

	// Complete writing on the ALREADY OPEN stream over new UDP port P2!
	if _, err := st.Write([]byte("chunk-on-port-2")); err != nil {
		t.Fatalf("Write after migration: %v", err)
	}
	if err := st.CloseWrite(); err != nil {
		t.Fatalf("CloseWrite after migration: %v", err)
	}

	fullEcho, err := io.ReadAll(st)
	if err != nil {
		t.Fatalf("ReadAll after migration failed: %v", err)
	}
	if want := "migrated-echo:chunk-on-port-1|chunk-on-port-2"; string(fullEcho) != want {
		t.Fatalf("stream continuity across UDP port migration failed: got %q, want %q", string(fullEcho), want)
	}

	// Verify WebTransport datagrams also flow over the migrated UDP port P2
	if err := wtSess.SendWebTransportDatagram([]byte("post-mig")); err != nil {
		t.Fatalf("SendWebTransportDatagram(post): %v", err)
	}
	postAck, err := wtSess.RecvWebTransportDatagram(ctx)
	if err != nil || string(postAck) != "dg-ack:post-mig" {
		t.Fatalf("post-migration datagram mismatch: %q err=%v", string(postAck), err)
	}

	// Confirm server recorded the client UDP migration and validated the new client address!
	srvConn := serverObservedConn.Load()
	if srvConn == nil {
		t.Fatalf("expected server connection reference")
	}
	if srvConn.RemoteAddr().String() != newExpectedAddr {
		t.Fatalf("expected server RemoteAddr=%s after migration, got %s", newExpectedAddr, srvConn.RemoteAddr().String())
	}
	if srvConn.PathValidation().MigrationCount() < 1 {
		t.Fatalf("expected server MigrationCount >= 1, got %d", srvConn.PathValidation().MigrationCount())
	}
}

func TestRFC9001ZeroRTTTicketStoreAndAntiReplayStrikeRegister(t *testing.T) {
	masterKey := []byte("0123456789abcdef0123456789abcdef-master-secret")
	strikeReg := NewAntiReplayStrikeRegister(5*time.Minute, 8192)
	store, err := NewZeroRTTTicketStore(masterKey, 2*time.Minute, strikeReg)
	if err != nil {
		t.Fatalf("NewZeroRTTTicketStore: %v", err)
	}

	now := time.Now().UTC()
	ticket, err := store.IssueTicket("client-edge-42", NextProtoH3, 4096, now)
	if err != nil {
		t.Fatalf("IssueTicket: %v", err)
	}

	dcid := []byte("srvcid01")
	scid := []byte("clicid01")
	earlyPayload := []byte("GET /api/v1/catalog HTTP/3.0")
	pkt, err := SealZeroRTTEarlyData(ticket, dcid, scid, 1, http.MethodGet, []WireFrame{{
		Type: wireFrameStreamBase,
		Stream: &StreamFrame{
			StreamID: 0,
			Offset:   0,
			Fin:      true,
			Data:     earlyPayload,
		},
	}})
	if err != nil {
		t.Fatalf("SealZeroRTTEarlyData: %v", err)
	}

	// Race 16 goroutines replaying the exact same 0-RTT packet simultaneously:
	// EXACTLY 1 goroutine must succeed and 15 must fail with ErrZeroRTTReplayRejected!
	var acceptedCount atomic.Int32
	var replayRejectedCount atomic.Int32
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, aErr := store.AcceptZeroRTTEarlyData(pkt, now.Add(5*time.Second))
			if aErr == nil {
				if res.ClientID == "client-edge-42" && res.ALPN == NextProtoH3 &&
					len(res.Frames) == 1 && bytes.Equal(res.Frames[0].Stream.Data, earlyPayload) {
					acceptedCount.Add(1)
				}
			} else if errors.Is(aErr, ErrZeroRTTReplayRejected) {
				replayRejectedCount.Add(1)
			} else {
				t.Errorf("unexpected error during concurrent 0-RTT check: %v", aErr)
			}
		}()
	}
	wg.Wait()

	if acceptedCount.Load() != 1 || replayRejectedCount.Load() != 15 {
		t.Fatalf("expected 1 accepted and 15 ErrZeroRTTReplayRejected, got accepted=%d rejected=%d",
			acceptedCount.Load(), replayRejectedCount.Load())
	}

	// Even minting a second 0-RTT packet with a fresh clientNonce from the SAME single-use ticket must be rejected!
	pktSameTicket, err := SealZeroRTTEarlyData(ticket, dcid, scid, 2, http.MethodGet, []WireFrame{{
		Type:   wireFramePing,
	}})
	if err != nil {
		t.Fatalf("SealZeroRTTEarlyData(2): %v", err)
	}
	if _, err := store.AcceptZeroRTTEarlyData(pktSameTicket, now.Add(6*time.Second)); !errors.Is(err, ErrZeroRTTReplayRejected) {
		t.Fatalf("expected ErrZeroRTTReplayRejected on reused ticket, got %v", err)
	}

	// Unsafe non-idempotent POST in 0-RTT must be rejected with ErrUnsafeZeroRTTMethod
	ticketUnsafe, _ := store.IssueTicket("client-edge-42", NextProtoH3, 4096, now)
	unsafePkt, _ := SealZeroRTTEarlyData(ticketUnsafe, dcid, scid, 1, http.MethodPost, []WireFrame{{Type: wireFramePing}})
	if _, err := store.AcceptZeroRTTEarlyData(unsafePkt, now.Add(time.Second)); !errors.Is(err, ErrUnsafeZeroRTTMethod) {
		t.Fatalf("expected ErrUnsafeZeroRTTMethod for 0-RTT POST, got %v", err)
	}

	// Expired ticket past TTL must return ErrTicketExpired
	ticketExp, _ := store.IssueTicket("client-edge-42", NextProtoH3, 4096, now)
	expPkt, _ := SealZeroRTTEarlyData(ticketExp, dcid, scid, 1, http.MethodHead, []WireFrame{{Type: wireFramePing}})
	if _, err := store.AcceptZeroRTTEarlyData(expPkt, now.Add(3*time.Minute)); !errors.Is(err, ErrTicketExpired) {
		t.Fatalf("expected ErrTicketExpired past 2m TTL, got %v", err)
	}

	// Exceeding max_early_data_size must return ErrEarlyDataLimitExceeded
	ticketSmall, _ := store.IssueTicket("client-edge-42", NextProtoH3, 32, now)
	bigPkt, _ := SealZeroRTTEarlyData(ticketSmall, dcid, scid, 1, http.MethodGet, []WireFrame{{
		Type:   wireFrameStreamBase,
		Stream: &StreamFrame{StreamID: 0, Data: bytes.Repeat([]byte("X"), 128), Fin: true},
	}})
	if _, err := store.AcceptZeroRTTEarlyData(bigPkt, now.Add(time.Second)); !errors.Is(err, ErrEarlyDataLimitExceeded) {
		t.Fatalf("expected ErrEarlyDataLimitExceeded, got %v", err)
	}
}

func TestRFC9221DatagramNegotiationMTUAndMultiSessionWebTransportQuarterStreamID(t *testing.T) {
	// 1. Transport parameter round-trip with max_datagram_frame_size
	rawTP := MarshalTransportParametersWithConfig(TransportParameters{
		InitialSourceConnID:  []byte("scid1234"),
		MaxIdleTimeoutMS:     15000,
		InitialMaxData:       1 << 20,
		MaxDatagramFrameSize: 1350,
	})
	parsedTP, err := ParseTransportParameters(rawTP)
	if err != nil {
		t.Fatalf("ParseTransportParameters failed: %v", err)
	}
	if parsedTP.MaxDatagramFrameSize != 1350 || string(parsedTP.InitialSourceConnID) != "scid1234" {
		t.Fatalf("unexpected parsed TransportParameters: %+v", parsedTP)
	}

	// 2. Live QUIC 0x30 and 0x31 DATAGRAM frames + MTU enforcement over real UDP sockets
	serverTLS, clientTLS := generateTestTLSCert(t)
	ln, err := ListenAddr("127.0.0.1:0", serverTLS)
	if err != nil {
		t.Fatalf("ListenAddr: %v", err)
	}
	defer ln.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	go func() {
		sConn, aErr := ln.Accept(ctx)
		if aErr != nil {
			return
		}
		for i := 0; i < 2; i++ {
			dg, rErr := sConn.ReceiveDatagram(ctx)
			if rErr != nil {
				return
			}
			if i == 0 {
				_ = sConn.SendDatagramNoLength(append([]byte("0x30:"), dg...))
			} else {
				_ = sConn.SendDatagram(append([]byte("0x31:"), dg...))
			}
		}
	}()

	cConn, err := DialAddr(ctx, ln.Addr().String(), clientTLS)
	if err != nil {
		t.Fatalf("DialAddr: %v", err)
	}
	defer cConn.Close()

	if cConn.PeerMaxDatagramFrameSize() != 65535 {
		t.Fatalf("expected negotiated PeerMaxDatagramFrameSize=65535, got %d", cConn.PeerMaxDatagramFrameSize())
	}

	// Enforce local path MTU limit
	cConn.SetMaxDatagramMTU(600)
	if err := cConn.SendDatagram(make([]byte, 700)); !errors.Is(err, ErrDatagramTooLarge) {
		t.Fatalf("expected ErrDatagramTooLarge when exceeding 600B path MTU, got %v", err)
	}

	// Test tiny 2-byte 0x30 (no-length) datagram + 0x31 (length-prefixed) datagram round-trips
	if err := cConn.SendDatagramNoLength([]byte("hi")); err != nil {
		t.Fatalf("SendDatagramNoLength: %v", err)
	}
	r0, err := cConn.ReceiveDatagram(ctx)
	if err != nil || string(r0) != "0x30:hi" {
		t.Fatalf("0x30 datagram mismatch: %q err=%v", string(r0), err)
	}

	if err := cConn.SendDatagram([]byte("frame-with-len")); err != nil {
		t.Fatalf("SendDatagram(0x31): %v", err)
	}
	r1, err := cConn.ReceiveDatagram(ctx)
	if err != nil || string(r1) != "0x31:frame-with-len" {
		t.Fatalf("0x31 datagram mismatch: %q err=%v", string(r1), err)
	}

	// 3. Multi-session RFC 9297 Quarter-Stream-ID WebTransport Datagram Multiplexing on ONE shared QUIC connection!
	mux := http.NewServeMux()
	for _, tag := range []string{"alpha", "beta"} {
		room := tag
		mux.HandleFunc("/wt/"+room, func(w http.ResponseWriter, r *http.Request) {
			sess, uErr := UpgradeWebTransport(w, r)
			if uErr != nil {
				return
			}
			go func() {
				for {
					dg, dErr := sess.RecvWebTransportDatagram(ctx)
					if dErr != nil {
						return
					}
					_ = sess.SendWebTransportDatagram([]byte(fmt.Sprintf("%s[qsid=%d]:%s", room, sess.QuarterStreamID(), string(dg))))
				}
			}()
		})
	}

	wtPC, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket: %v", err)
	}
	h3Srv := NewHTTP3Server(mux, serverTLS)
	if err := h3Srv.StartPacketConn(wtPC, true); err != nil {
		t.Fatalf("StartPacketConn: %v", err)
	}
	defer h3Srv.Close()

	sharedConn, err := DialAddr(ctx, h3Srv.Addr().String(), clientTLS)
	if err != nil {
		t.Fatalf("DialAddr(shared): %v", err)
	}
	defer sharedConn.Close()
	_ = sendControlSettings(sharedConn)

	sessAlpha, err := DialWebTransportOnConn(ctx, sharedConn, "https://"+h3Srv.Addr().String()+"/wt/alpha")
	if err != nil {
		t.Fatalf("DialWebTransportOnConn(alpha): %v", err)
	}
	defer sessAlpha.Close()

	sessBeta, err := DialWebTransportOnConn(ctx, sharedConn, "https://"+h3Srv.Addr().String()+"/wt/beta")
	if err != nil {
		t.Fatalf("DialWebTransportOnConn(beta): %v", err)
	}
	defer sessBeta.Close()

	if sessAlpha.QuarterStreamID() == sessBeta.QuarterStreamID() {
		t.Fatalf("expected distinct RFC 9297 Quarter-Stream-IDs on shared QUIC conn, got %d", sessAlpha.QuarterStreamID())
	}

	// Interleave datagrams on Beta first, then Alpha — verifying zero cross-talk and zero HOL blocking!
	if err := sessBeta.SendWebTransportDatagram([]byte("telemetry-2")); err != nil {
		t.Fatalf("sessBeta.SendWebTransportDatagram: %v", err)
	}
	if err := sessAlpha.SendWebTransportDatagram([]byte("telemetry-1")); err != nil {
		t.Fatalf("sessAlpha.SendWebTransportDatagram: %v", err)
	}

	gotAlpha, err := sessAlpha.RecvWebTransportDatagram(ctx)
	if err != nil {
		t.Fatalf("sessAlpha.RecvWebTransportDatagram: %v", err)
	}
	gotBeta, err := sessBeta.RecvWebTransportDatagram(ctx)
	if err != nil {
		t.Fatalf("sessBeta.RecvWebTransportDatagram: %v", err)
	}

	wantAlpha := fmt.Sprintf("alpha[qsid=%d]:telemetry-1", sessAlpha.QuarterStreamID())
	wantBeta := fmt.Sprintf("beta[qsid=%d]:telemetry-2", sessBeta.QuarterStreamID())
	if string(gotAlpha) != wantAlpha {
		t.Fatalf("alpha datagram mismatch: got %q, want %q", string(gotAlpha), wantAlpha)
	}
	if string(gotBeta) != wantBeta {
		t.Fatalf("beta datagram mismatch: got %q, want %q", string(gotBeta), wantBeta)
	}
}

func BenchmarkAntiReplayStrikeRegister(b *testing.B) {
	reg := NewAntiReplayStrikeRegister(10*time.Minute, 131072)
	now := time.Now().UTC()
	var buf [16]byte

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		binary.LittleEndian.PutUint64(buf[0:8], uint64(i))
		binary.LittleEndian.PutUint64(buf[8:16], 0xCAFEBABE12345678)
		_ = reg.CheckAndStrike(buf[:], now)
	}
}

func BenchmarkZeroRTTTicketSealAndAccept(b *testing.B) {
	store, err := NewZeroRTTTicketStore([]byte("0123456789abcdef0123456789abcdef"), 5*time.Minute, nil)
	if err != nil {
		b.Fatal(err)
	}
	now := time.Now().UTC()
	dcid := []byte("srvcid01")
	scid := []byte("clicid01")
	frames := []WireFrame{{
		Type:   wireFrameStreamBase,
		Stream: &StreamFrame{StreamID: 0, Data: []byte("GET /healthz HTTP/3.0"), Fin: true},
	}}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tkt, err := store.IssueTicket("bench-client", NextProtoH3, 8192, now)
		if err != nil {
			b.Fatal(err)
		}
		pkt, err := SealZeroRTTEarlyData(tkt, dcid, scid, uint64(i+1), http.MethodGet, frames)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := store.AcceptZeroRTTEarlyData(pkt, now); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkWebTransportQuarterStreamDatagramCodec(b *testing.B) {
	payload := []byte("realtime-pose-quat-xyz-60hz-payload")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		enc := EncodeWebTransportDatagram(16, payload)
		sid, dec, err := DecodeWebTransportDatagram(enc)
		if err != nil || sid != 16 || len(dec) != len(payload) {
			b.Fatal("codec mismatch")
		}
	}
}
