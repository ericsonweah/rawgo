package webrtc

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestRFC8489STUNIntegrityFingerprintICELiteAndConsentFreshness(t *testing.T) {
	txID := [12]byte{0x10, 0x20, 0x30, 0x40, 0x50, 0x60, 0x70, 0x80, 0x90, 0xA0, 0xB0, 0xC0}
	key := []byte("ice-secret-password-24ch")

	// 1. IPv4 + IPv6 XOR-MAPPED-ADDRESS, MESSAGE-INTEGRITY (HMAC-SHA1), and FINGERPRINT (CRC32 ^ 0x5354554e)
	for _, tc := range []struct {
		ip   string
		port uint16
	}{
		{"198.51.100.77", 51234},
		{"2001:db8::abcd:1234", 60001},
	} {
		pkt, err := EncodeSTUNBinding(STUNBindingParams{
			MessageType:       STUNBindingSuccess,
			TransactionID:     txID,
			Username:          "srvUfrag:cliUfrag",
			MappedIP:          tc.ip,
			MappedPort:        tc.port,
			Priority:          1853824767,
			UseCandidate:      true,
			HasICEControlling: true,
			ICEControlling:    0xCAFEBABE12345678,
			IntegrityKey:      key,
		})
		if err != nil {
			t.Fatalf("EncodeSTUNBinding(%s): %v", tc.ip, err)
		}
		if binary.BigEndian.Uint32(pkt[4:8]) != 0x2112A442 {
			t.Fatalf("expected RFC 8489 magic cookie 0x2112A442")
		}

		parsed, err := ParseSTUNMessage(pkt, key)
		if err != nil {
			t.Fatalf("ParseSTUNMessage(%s): %v", tc.ip, err)
		}
		if !parsed.IntegrityPresent || !parsed.IntegrityOK || !parsed.FingerprintPresent || !parsed.FingerprintOK {
			t.Fatalf("expected valid MESSAGE-INTEGRITY and FINGERPRINT, got %+v", parsed)
		}
		if parsed.MappedIP != tc.ip || parsed.MappedPort != tc.port || !parsed.UseCandidate || parsed.ICEControlling != 0xCAFEBABE12345678 {
			t.Fatalf("unexpected decoded STUN fields for %s: %+v", tc.ip, parsed)
		}

		// Tamper with integrity key -> ErrSTUNIntegrityMismatch
		if _, err := ParseSTUNMessage(pkt, []byte("wrong-key")); !errors.Is(err, ErrSTUNIntegrityMismatch) {
			t.Fatalf("expected ErrSTUNIntegrityMismatch on wrong key, got %v", err)
		}

		// Tamper with final FINGERPRINT byte -> ErrSTUNFingerprintMismatch
		corruptFP := append([]byte(nil), pkt...)
		corruptFP[len(corruptFP)-1] ^= 0x01
		if _, err := ParseSTUNMessage(corruptFP, key); !errors.Is(err, ErrSTUNFingerprintMismatch) {
			t.Fatalf("expected ErrSTUNFingerprintMismatch on corrupted fingerprint, got %v", err)
		}
	}

	// 2. RFC 7675 Consent Freshness Jitter & 30s Timeout / Immediate Revocation
	consent := NewConsentFreshnessTracker(5*time.Second, 30*time.Second)
	if minD, maxD := consent.NextProbeDelay(0.0), consent.NextProbeDelay(1.0); minD != 4*time.Second || maxD != 6*time.Second {
		t.Fatalf("expected RFC 7675 [4s, 6s] jitter range, got [%v, %v]", minD, maxD)
	}
	t0 := time.Now()
	if consent.HasConsent(t0) {
		t.Fatalf("expected false consent prior to first authenticated check")
	}
	consent.RecordProbeSent(txID, t0)
	if !consent.RecordAuthenticatedCheck(txID, true, t0.Add(10*time.Millisecond)) {
		t.Fatalf("expected valid consent refresh")
	}
	if !consent.HasConsent(t0.Add(29 * time.Second)) {
		t.Fatalf("expected consent valid at +29s")
	}
	if consent.HasConsent(t0.Add(31 * time.Second)) {
		t.Fatalf("expected consent expired at +31s (> 30s RFC 7675 limit)")
	}
	consent.RecordProbeSent(txID, t0.Add(32*time.Second))
	consent.RecordAuthenticatedCheck(txID, true, t0.Add(32*time.Second))
	consent.Revoke()
	if consent.HasConsent(t0.Add(32 * time.Second)) {
		t.Fatalf("expected immediate consent loss after Revoke()")
	}
}

func TestLiveLoopbackUDPICEHandshakeDCEPAndPartialReliableFraming(t *testing.T) {
	// Bind two live 127.0.0.1:0 UDP endpoints
	peerA, err := NewUDPDataChannelEndpoint("127.0.0.1:0", "ufragA", "pwdA-0123456789abcdef", 10*time.Millisecond)
	if err != nil {
		t.Fatalf("NewUDPDataChannelEndpoint A: %v", err)
	}
	defer peerA.Close()

	peerB, err := NewUDPDataChannelEndpoint("127.0.0.1:0", "ufragB", "pwdB-fedcba9876543210", 10*time.Millisecond)
	if err != nil {
		t.Fatalf("NewUDPDataChannelEndpoint B: %v", err)
	}
	defer peerB.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Sending DataChannel frames prior to RFC 7675 ICE consent must fail with ErrConsentExpired
	if _, err := peerA.Send(ctx, 1, true, []byte("unconsented")); !errors.Is(err, ErrConsentExpired) {
		t.Fatalf("expected ErrConsentExpired prior to ICE handshake, got %v", err)
	}

	// 2. Perform live authenticated RFC 8489 STUN / ICE-Lite connectivity & nomination handshake over 127.0.0.1:0 UDP
	stunResp, err := peerA.ConnectICE(ctx, peerB.LocalAddr(), "ufragB", "pwdB-fedcba9876543210")
	if err != nil {
		t.Fatalf("peerA.ConnectICE: %v", err)
	}
	if stunResp.MappedIP != "127.0.0.1" || int(stunResp.MappedPort) != peerA.LocalAddr().Port {
		t.Fatalf("expected XOR-MAPPED-ADDRESS 127.0.0.1:%d, got %s:%d",
			peerA.LocalAddr().Port, stunResp.MappedIP, stunResp.MappedPort)
	}
	nomPair, ok := peerB.ICELite().NominatedPair()
	if !ok || nomPair.State != PairSucceeded || nomPair.Remote.Port != peerA.LocalAddr().Port {
		t.Fatalf("expected peerB ICE-Lite nominated Succeeded pair for peerA port %d, got ok=%v pair=%+v",
			peerA.LocalAddr().Port, ok, nomPair)
	}

	// Verify RFC 8832 DCEP wire encoding bytes explicitly (0x03 OPEN and 0x02 ACK)
	rawOpen, err := EncodeDCEPOpen(DCEPOpenMessage{
		ChannelType:          DCEPChannelPartialReliableRexmit,
		Priority:             512,
		ReliabilityParameter: 2,
		Label:                "game-state",
		Protocol:             "json",
	})
	if err != nil || rawOpen[0] != 0x03 {
		t.Fatalf("expected DCEP DATA_CHANNEL_OPEN leading byte 0x03, got %v err=%v", rawOpen, err)
	}
	decType, decOpen, err := DecodeDCEPMessage(rawOpen)
	if err != nil || decType != 0x03 || decOpen.Label != "game-state" || decOpen.ReliabilityParameter != 2 {
		t.Fatalf("DecodeDCEPMessage mismatch: type=%x open=%+v err=%v", decType, decOpen, err)
	}
	if ackWire := EncodeDCEPAck(); len(ackWire) != 1 || ackWire[0] != 0x02 {
		t.Fatalf("expected 1-byte DCEP ACK 0x02, got %v", ackWire)
	}

	// 3. Stream 1: RFC 8832 Ordered Reliable DataChannel over live UDP with simulated 1st-attempt packet drop
	if err := peerA.OpenChannel(ctx, 1, DCEPOpenMessage{
		ChannelType: DCEPChannelReliable,
		Priority:    256,
		Label:       "chat-reliable",
	}); err != nil {
		t.Fatalf("OpenChannel(stream 1): %v", err)
	}

	var droppedOnce atomic.Bool
	peerA.SetOutboundDropFilter(func(_ uint32, attempt int) bool {
		if attempt == 0 && droppedOnce.CompareAndSwap(false, true) {
			return true // drop first attempt of msg-0; reliable channel must retransmit and deliver in order!
		}
		return false
	})

	for _, s := range []string{"msg-0", "msg-1", "msg-2"} {
		delivered, err := peerA.Send(ctx, 1, true, []byte(s))
		if err != nil || !delivered {
			t.Fatalf("reliable Send(%q): delivered=%v err=%v", s, delivered, err)
		}
	}
	peerA.SetOutboundDropFilter(nil)

	for idx, want := range []string{"msg-0", "msg-1", "msg-2"} {
		select {
		case got := <-peerB.Messages():
			if got.StreamID != 1 || int(got.SSN) != idx || !got.IsString || string(got.Data) != want {
				t.Fatalf("stream 1 msg %d mismatch: got %+v (%q), want %q", idx, got, string(got.Data), want)
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for reliable message %q", want)
		}
	}

	// 4. Stream 3: Ordered Partial-Reliable maxRetransmits = 1 (0x01):
	// Drop all transmissions of first message => abandoned after 1 retransmit, ForwardSSN unblocks second message!
	if err := peerA.OpenChannel(ctx, 3, DCEPOpenMessage{
		ChannelType:          DCEPChannelPartialReliableRexmit,
		ReliabilityParameter: 1, // maxRetransmits = 1
		Label:                "telemetry-rexmit",
	}); err != nil {
		t.Fatalf("OpenChannel(stream 3): %v", err)
	}

	var dropTargetTSN atomic.Uint32
	peerA.SetOutboundDropFilter(func(tsn uint32, _ int) bool {
		if target := dropTargetTSN.Load(); target == 0 {
			dropTargetTSN.Store(tsn)
			return true
		} else if tsn == target {
			return true // drop initial + retry => exceeds maxRetransmits=1
		}
		return false
	})

	delivDrop, err := peerA.Send(ctx, 3, false, []byte("ephemeral-dropped"))
	if err != nil || delivDrop {
		t.Fatalf("expected partial-reliable rexmit packet to be abandoned cleanly (delivered=false), got delivered=%v err=%v", delivDrop, err)
	}
	peerA.SetOutboundDropFilter(nil)

	delivNext, err := peerA.Send(ctx, 3, false, []byte("surviving-ordered-ssn1"))
	if err != nil || !delivNext {
		t.Fatalf("expected subsequent ordered message to succeed, got delivered=%v err=%v", delivNext, err)
	}
	select {
	case got := <-peerB.Messages():
		if got.StreamID != 3 || !bytes.Equal(got.Data, []byte("surviving-ordered-ssn1")) {
			t.Fatalf("expected surviving-ordered-ssn1 without HOL blocking, got %+v (%q)", got, string(got.Data))
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for stream 3 post-ForwardSSN message")
	}

	// 5. Stream 5: Ordered Partial-Reliable maxPacketLifeTime = 12 ms (0x02)
	if err := peerA.OpenChannel(ctx, 5, DCEPOpenMessage{
		ChannelType:          DCEPChannelPartialReliableTimed,
		ReliabilityParameter: 12, // 12ms maxPacketLifeTime
		Label:                "video-meta-timed",
	}); err != nil {
		t.Fatalf("OpenChannel(stream 5): %v", err)
	}

	dropTargetTSN.Store(0)
	peerA.SetOutboundDropFilter(func(tsn uint32, _ int) bool {
		if target := dropTargetTSN.Load(); target == 0 {
			dropTargetTSN.Store(tsn)
			return true
		} else if tsn == target {
			return true
		}
		return false
	})

	delivTimedDrop, err := peerA.Send(ctx, 5, true, []byte("expired-frame"))
	if err != nil || delivTimedDrop {
		t.Fatalf("expected timed packet to expire after 12ms (delivered=false), got delivered=%v err=%v", delivTimedDrop, err)
	}
	peerA.SetOutboundDropFilter(nil)

	delivTimedNext, err := peerA.Send(ctx, 5, true, []byte("fresh-frame-ssn1"))
	if err != nil || !delivTimedNext {
		t.Fatalf("expected fresh-frame-ssn1 to deliver, got delivered=%v err=%v", delivTimedNext, err)
	}
	select {
	case got := <-peerB.Messages():
		if got.StreamID != 5 || string(got.Data) != "fresh-frame-ssn1" {
			t.Fatalf("expected fresh-frame-ssn1 on stream 5, got %+v (%q)", got, string(got.Data))
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for stream 5 post-lifetime message")
	}
}

func BenchmarkRFC8489STUNEncodeAndParse(b *testing.B) {
	txID := [12]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	key := []byte("ice-bench-password-123456")
	params := STUNBindingParams{
		MessageType:   STUNBindingSuccess,
		TransactionID: txID,
		Username:      "uB:uA",
		MappedIP:      "203.0.113.99",
		MappedPort:    54321,
		IntegrityKey:  key,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pkt, err := EncodeSTUNBinding(params)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := ParseSTUNMessage(pkt, key); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDCEPOpenEncodeDecode(b *testing.B) {
	msg := DCEPOpenMessage{
		ChannelType:          DCEPChannelPartialReliableRexmit,
		Priority:             512,
		ReliabilityParameter: 3,
		Label:                "realtime-events",
		Protocol:             "rawgo-v1",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		raw, err := EncodeDCEPOpen(msg)
		if err != nil {
			b.Fatal(err)
		}
		if _, _, err := DecodeDCEPMessage(raw); err != nil {
			b.Fatal(err)
		}
	}
}
