package live

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeTCPWorkspaceWorkloadAuthFramingAndCrossTransportBroadcast(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	store, err := NewDurableDocumentStore(filepath.Join(t.TempDir(), "tcp_live_store.json"))
	if err != nil {
		t.Fatalf("NewDurableDocumentStore: %v", err)
	}
	eng, srv := setupWorkspaceTestEngine(t, store, func(cfg *Config) {
		cfg.MaxMessageBytes = 8192
		cfg.HeartbeatInterval = 200 * time.Millisecond
	})
	secret := eng.cfg.Secret

	// Start Native TCP server for CLI/desktop operator workload
	tcpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen tcp: %v", err)
	}
	defer func() { _ = tcpLn.Close() }()
	go func() {
		_ = eng.ServeNativeTCP(ctx, tcpLn, NativeTCPConfig{
			MaxFrameBytes:    8192,
			HandshakeTimeout: 2 * time.Second,
		})
	}()

	// 1. Verify unauthenticated first frame (sending "mount" before "auth") fails closed
	rawUnauth, err := net.DialTimeout("tcp", tcpLn.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("Dial unauth: %v", err)
	}
	if err := WriteLengthPrefixedEnvelope(rawUnauth, Envelope{
		Version:   ProtocolVersion,
		Type:      "mount",
		ID:        "editor-unauth",
		Component: "workspace-editor",
	}, 8192); err != nil {
		t.Fatalf("WriteLengthPrefixedEnvelope unauth: %v", err)
	}
	unauthAck, err := ReadLengthPrefixedEnvelope(rawUnauth, 8192)
	_ = rawUnauth.Close()
	if err != nil {
		t.Fatalf("ReadLengthPrefixedEnvelope unauth: %v", err)
	}
	if unauthAck.Status != "error" || unauthAck.ErrorCode != "unauthorized" {
		t.Fatalf("expected unauthorized error ack for unauthenticated first frame, got %+v", unauthAck)
	}

	// 2. Verify invalid token is rejected
	if _, err := DialNativeTCP(ctx, tcpLn.Addr().String(), "forged.token", 8192); err == nil {
		t.Fatalf("expected DialNativeTCP with forged token to fail")
	}

	// 3. Verify oversized frame header (> MaxFrameBytes = 8192) is rejected before allocation
	rawOversized, err := net.DialTimeout("tcp", tcpLn.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("Dial oversized: %v", err)
	}
	var oversizeHdr [4]byte
	binary.BigEndian.PutUint32(oversizeHdr[:], 65536) // > 8192 MaxFrameBytes
	_, _ = rawOversized.Write(oversizeHdr[:])
	oversizeAck, err := ReadLengthPrefixedEnvelope(rawOversized, 8192)
	_ = rawOversized.Close()
	if err != nil {
		t.Fatalf("ReadLengthPrefixedEnvelope oversize: %v", err)
	}
	if oversizeAck.ErrorCode != "frame_too_large" {
		t.Fatalf("expected frame_too_large errorCode, got %+v", oversizeAck)
	}

	// 4. Connect WebSocket browser peer subscribed to tenant-acme incident-runbook-42
	bobPrincipal := newWorkspaceTestPrincipal("sess-bob-ws", "bob-ops", "tenant-acme", "reviewer")
	compID := "editor-incident-runbook-42"
	mountParams := Params{
		"doc_id":    "incident-runbook-42",
		"tenant_id": "tenant-acme",
	}
	bobMount, err := mountWorkspaceSSR(eng, bobPrincipal, compID, mountParams)
	if err != nil {
		t.Fatalf("mountWorkspaceSSR bob: %v", err)
	}
	wsPeer := dialPrincipalWS(t, srv.URL, bobPrincipal)
	if err := wsPeer.WriteJSON(Envelope{
		Version:   ProtocolVersion,
		Type:      "mount",
		ID:        compID,
		Component: "workspace-editor",
		Snapshot:  bobMount.Snapshot,
	}); err != nil {
		t.Fatalf("wsPeer mount: %v", err)
	}
	_ = readUntilEnvelope(t, wsPeer, func(env Envelope) bool {
		return env.Type == "ack" && env.Status == "mounted"
	})

	// 5. Mint HMAC native TCP token for alice-eng (tenant-acme) and connect NativeTCPClient
	alicePrincipal := newWorkspaceTestPrincipal("sess-alice-tcp", "alice-eng", "tenant-acme", "editor")
	aliceToken, err := IssueHMACNativeTCPToken(secret, alicePrincipal, 10*time.Minute, time.Now())
	if err != nil {
		t.Fatalf("IssueHMACNativeTCPToken: %v", err)
	}
	tcpClient, err := DialNativeTCP(ctx, tcpLn.Addr().String(), aliceToken, 64<<10)
	if err != nil {
		t.Fatalf("DialNativeTCP alice: %v", err)
	}
	defer func() { _ = tcpClient.Close() }()

	// Mount component for alice and attach over TCP
	aliceMount, err := mountWorkspaceSSR(eng, alicePrincipal, compID, mountParams)
	if err != nil {
		t.Fatalf("mountWorkspaceSSR alice: %v", err)
	}
	if err := tcpClient.Send(Envelope{
		Version:   ProtocolVersion,
		Type:      "mount",
		ID:        compID,
		Component: "workspace-editor",
		Snapshot:  aliceMount.Snapshot,
	}); err != nil {
		t.Fatalf("tcpClient mount: %v", err)
	}
	tcpMountAck, err := tcpClient.ReadEnvelope(3 * time.Second)
	if err != nil || tcpMountAck.Status != "mounted" {
		t.Fatalf("expected tcp mounted ack, got %+v (err=%v)", tcpMountAck, err)
	}

	// 6. Execute SaveDocument over Native TCP and verify patch + ack + cross-transport WS broadcast
	if err := tcpClient.Send(Envelope{
		Version:  ProtocolVersion,
		Type:     "action",
		ID:       compID,
		Action:   "SaveDocument",
		ActionID: "tcp-act-save-1",
		Revision: tcpMountAck.Revision,
		Params: Params{
			"title":   "Native TCP Operator Revision",
			"summary": "Updated from native TCP terminal with full length-prefixed framing.",
			"ownerEmail": "alice@acme.example",
			"severity": "critical",
			"notes":   "Committed over 4-byte big-endian length-prefixed TCP with full authorization.",
		},
	}); err != nil {
		t.Fatalf("tcpClient SaveDocument: %v", err)
	}

	var gotTCPPatch, gotTCPAck bool
	for !(gotTCPPatch && gotTCPAck) {
		env, rErr := tcpClient.ReadEnvelope(3 * time.Second)
		if rErr != nil {
			t.Fatalf("tcpClient ReadEnvelope after SaveDocument: %v", rErr)
		}
		switch env.Type {
		case "patch":
			if env.ID == compID && strings.Contains(env.HTML, "Native TCP Operator Revision") {
				gotTCPPatch = true
			}
		case "ack":
			if env.ActionID == "tcp-act-save-1" {
				if env.Status != "ok" {
					t.Fatalf("expected tcp SaveDocument ack status=ok, got %+v", env)
				}
				gotTCPAck = true
			}
		}
	}

	// Verify WebSocket peer received the real-time broadcast patch from the TCP commit
	wsBroadcast := readUntilEnvelope(t, wsPeer, func(env Envelope) bool {
		return env.Type == "patch" && env.ID == compID
	})
	if !strings.Contains(wsBroadcast.HTML, "Native TCP Operator Revision") {
		t.Fatalf("expected WebSocket peer to receive broadcast from TCP commit, got HTML:\n%s", wsBroadcast.HTML)
	}

	// 7. Replay the same ActionID over TCP and verify replay-safe duplicate_ignored ack
	if err := tcpClient.Send(Envelope{
		Version:  ProtocolVersion,
		Type:     "action",
		ID:       compID,
		Action:   "SaveDocument",
		ActionID: "tcp-act-save-1",
		Revision: tcpMountAck.Revision,
		Params: Params{
			"title":      "Native TCP Operator Revision",
			"summary":    "Updated from native TCP terminal with full length-prefixed framing.",
			"ownerEmail": "alice@acme.example",
			"severity":   "critical",
			"notes":      "Committed over 4-byte big-endian length-prefixed TCP with full authorization.",
		},
	}); err != nil {
		t.Fatalf("tcpClient replay SaveDocument: %v", err)
	}
	replayAck, err := tcpClient.ReadEnvelope(3 * time.Second)
	if err != nil || replayAck.Status != "duplicate_ignored" {
		t.Fatalf("expected duplicate_ignored ack on TCP replay, got %+v (err=%v)", replayAck, err)
	}

	// 8. Revoke alice's TCP session and verify immediate session_expired notification and socket close
	if closed := eng.RevokeSession("sess-alice-tcp"); closed != 1 {
		t.Fatalf("expected RevokeSession(sess-alice-tcp) to close 1 TCP connection, got %d", closed)
	}
	revEnv, err := tcpClient.ReadEnvelope(2 * time.Second)
	if err == nil && revEnv.Event != "session_expired" && revEnv.ErrorCode != "session_expired" {
		t.Fatalf("expected session_expired frame before TCP close, got %+v", revEnv)
	}
}

func TestUDPTelemetryEphemeralSignalsAndSecurityControls(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	store, err := NewDurableDocumentStore(filepath.Join(t.TempDir(), "udp_live_store.json"))
	if err != nil {
		t.Fatalf("NewDurableDocumentStore: %v", err)
	}
	eng, srv := setupWorkspaceTestEngine(t, store, nil)
	secret := eng.cfg.Secret

	udpSrv := eng.NewUDPTelemetryServer(UDPTelemetryConfig{
		MaxDatagramBytes: 512,
		MaxClockSkew:     15 * time.Second,
		RateLimitPerSec:  50,
		RateLimitBurst:   100,
	})

	room := WorkspaceRoomName("tenant-acme", "incident-runbook-42")

	// 1. Reject state-changing operations ("action", "mount") over UDP
	actionAttempt := UDPTelemetryPacket{
		Version:   ProtocolVersion,
		Type:      "action",
		SessionID: "sess-alice",
		UserID:    "alice-eng",
		TenantID:  "tenant-acme",
		Room:      room,
		Nonce:     "nonce-action-1",
		Payload:   map[string]any{"title": "Illegal UDP Mutation"},
	}
	_ = SignUDPTelemetryPacket(secret, &actionAttempt, time.Now())
	rawAction, _ := json.Marshal(actionAttempt)
	if err := udpSrv.ProcessDatagram(ctx, rawAction, nil); !errors.Is(err, ErrUDPStateMutationForbidden) {
		t.Fatalf("expected ErrUDPStateMutationForbidden for UDP action packet, got %v", err)
	}

	// 2. Reject oversized datagrams (> 512 bytes)
	oversized := make([]byte, 600)
	if err := udpSrv.ProcessDatagram(ctx, oversized, nil); !errors.Is(err, ErrUDPDatagramTooLarge) {
		t.Fatalf("expected ErrUDPDatagramTooLarge, got %v", err)
	}

	// 3. Reject forged HMAC signature
	forged := UDPTelemetryPacket{
		Version:     ProtocolVersion,
		Type:        "cursor_ephemeral",
		SessionID:   "sess-alice",
		UserID:      "alice-eng",
		TenantID:    "tenant-acme",
		Room:        room,
		Nonce:       "nonce-forged-1",
		TimestampMs: time.Now().UnixMilli(),
		Signature:   "deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef",
	}
	rawForged, _ := json.Marshal(forged)
	if err := udpSrv.ProcessDatagram(ctx, rawForged, nil); !errors.Is(err, ErrUDPInvalidSignature) {
		t.Fatalf("expected ErrUDPInvalidSignature, got %v", err)
	}

	// 4. Reject expired timestamp outside MaxClockSkew (15s)
	stale := UDPTelemetryPacket{
		Version:     ProtocolVersion,
		Type:        "cursor_ephemeral",
		SessionID:   "sess-alice",
		UserID:      "alice-eng",
		TenantID:    "tenant-acme",
		Room:        room,
		Nonce:       "nonce-stale-1",
		TimestampMs: time.Now().Add(-2 * time.Minute).UnixMilli(),
	}
	_ = SignUDPTelemetryPacket(secret, &stale, time.Now())
	rawStale, _ := json.Marshal(stale)
	if err := udpSrv.ProcessDatagram(ctx, rawStale, nil); !errors.Is(err, ErrUDPReplayOrSkew) {
		t.Fatalf("expected ErrUDPReplayOrSkew for stale packet, got %v", err)
	}

	// 5. Reject cross-tenant room injection (tenant-other attempting to emit into tenant-acme room)
	crossTenant := UDPTelemetryPacket{
		Version:   ProtocolVersion,
		Type:      "cursor_ephemeral",
		SessionID: "sess-mallory",
		UserID:    "user-mallory",
		TenantID:  "tenant-other",
		Room:      room,
		Nonce:     "nonce-cross-tenant-1",
		Payload:   map[string]any{"line": 1},
	}
	_ = SignUDPTelemetryPacket(secret, &crossTenant, time.Now())
	rawCross, _ := json.Marshal(crossTenant)
	if err := udpSrv.ProcessDatagram(ctx, rawCross, nil); !errors.Is(err, ErrUnauthorizedRoom) {
		t.Fatalf("expected ErrUnauthorizedRoom for cross-tenant UDP packet, got %v", err)
	}

	// 6. Start real UDP socket and verify authorized fan-out to WebSocket room subscriber
	bobPrincipal := newWorkspaceTestPrincipal("sess-bob-sub", "bob-ops", "tenant-acme", "reviewer")
	compID := "editor-incident-runbook-42"
	bobMount, err := mountWorkspaceSSR(eng, bobPrincipal, compID, Params{
		"doc_id":    "incident-runbook-42",
		"tenant_id": "tenant-acme",
	})
	if err != nil {
		t.Fatalf("mountWorkspaceSSR bob: %v", err)
	}
	wsSub := dialPrincipalWS(t, srv.URL, bobPrincipal)
	_ = wsSub.WriteJSON(Envelope{
		Version:   ProtocolVersion,
		Type:      "mount",
		ID:        compID,
		Component: "workspace-editor",
		Snapshot:  bobMount.Snapshot,
	})
	_ = readUntilEnvelope(t, wsSub, func(env Envelope) bool {
		return env.Type == "ack" && env.Status == "mounted"
	})

	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.ListenPacket udp: %v", err)
	}
	defer func() { _ = pc.Close() }()
	go func() {
		_ = udpSrv.ServePacketConn(ctx, pc)
	}()

	validPkt := UDPTelemetryPacket{
		Version:     ProtocolVersion,
		Type:        "cursor_ephemeral",
		SessionID:   "sess-alice-udp",
		UserID:      "alice-eng",
		TenantID:    "tenant-acme",
		Room:        room,
		ComponentID: compID,
		Nonce:       "nonce-valid-cursor-1",
		Payload: map[string]any{
			"line":   42,
			"column": 8,
		},
	}
	if err := SignUDPTelemetryPacket(secret, &validPkt, time.Now()); err != nil {
		t.Fatalf("SignUDPTelemetryPacket: %v", err)
	}
	rawValid, _ := json.Marshal(validPkt)

	udpConn, err := net.Dial("udp", pc.LocalAddr().String())
	if err != nil {
		t.Fatalf("net.Dial udp: %v", err)
	}
	defer func() { _ = udpConn.Close() }()
	if _, err := udpConn.Write(rawValid); err != nil {
		t.Fatalf("udpConn.Write: %v", err)
	}

	evFrame := readUntilEnvelope(t, wsSub, func(env Envelope) bool {
		return env.Type == "event" && env.Event == "live:ephemeral_telemetry"
	})
	if evFrame.Room != room {
		t.Fatalf("expected live:ephemeral_telemetry event frame in room %q, got %+v", room, evFrame)
	}

	// 7. Replaying the exact same UDP datagram nonce is rejected
	if err := udpSrv.ProcessDatagram(ctx, rawValid, nil); !errors.Is(err, ErrUDPReplayOrSkew) {
		t.Fatalf("expected ErrUDPReplayOrSkew on replayed UDP nonce, got %v", err)
	}

	stats := udpSrv.Stats()
	if stats.AcceptedDatagrams != 1 || stats.RejectedStateMutations != 1 || stats.RejectedOversized != 1 || stats.RejectedInvalidMAC != 1 || stats.RejectedReplayOrSkew != 2 || stats.RejectedUnauthorized != 1 {
		t.Fatalf("unexpected UDPTelemetryStats: %+v", stats)
	}
}
