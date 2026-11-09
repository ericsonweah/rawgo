package quic

import (
	"bytes"
	"testing"
	"time"
)

func TestQUICVarIntFramingHoLFreeStreamsCongestionAndZeroRTT(t *testing.T) {
	// 1. RFC 9000 VarInt round-trip across 1, 2, 4, and 8 byte boundaries
	samples := []uint64{0, 63, 64, 16383, 16384, 1073741823, 1073741824, 1<<45 + 77}
	for _, v := range samples {
		enc := EncodeVarInt(nil, v)
		dec, n, err := DecodeVarInt(enc)
		if err != nil || n != len(enc) || dec != v {
			t.Fatalf("VarInt(%d) round-trip mismatch: got (%d, %d, %v)", v, dec, n, err)
		}
	}

	// 2. Head-of-line-free out-of-order stream reassembly
	secret := []byte("0123456789abcdef0123456789abcdef")
	mux := NewMultiplexer(secret, 1200)
	now := time.Now()

	// Send Stream 0 out-of-order (offset 5 first, while offset 0 is missing) AND Stream 4 in-order (offset 0).
	// Stream 4 must deliver immediately even though Stream 0 has a gap!
	pkt1 := Packet{
		Header: PacketHeader{Type: PacketTypeOneRTT, DestConnID: 0xAA, SrcConnID: 0xBB, PacketNumber: 1},
		Frames: []Frame{
			{Type: FrameTypeStream, Stream: &StreamFrame{StreamID: 0, Offset: 5, Fin: true, Data: []byte("world")}},
			{Type: FrameTypeStream, Stream: &StreamFrame{StreamID: 4, Offset: 0, Fin: true, Data: []byte("stream-4-independent")}},
		},
	}
	raw1 := SealPacket(pkt1, secret)
	_, delivered1, err := mux.IngestPacket(raw1, now)
	if err != nil {
		t.Fatalf("IngestPacket(1) failed: %v", err)
	}
	if string(delivered1[4]) != "stream-4-independent" {
		t.Fatalf("expected Stream 4 delivered without HoL blocking, got %q", string(delivered1[4]))
	}
	if len(delivered1[0]) != 0 {
		t.Fatalf("expected Stream 0 held until gap at offset 0 arrives, got %q", string(delivered1[0]))
	}

	// Now deliver missing offset 0 for Stream 0
	pkt2 := Packet{
		Header: PacketHeader{Type: PacketTypeOneRTT, DestConnID: 0xAA, SrcConnID: 0xBB, PacketNumber: 2},
		Frames: []Frame{
			{Type: FrameTypeStream, Stream: &StreamFrame{StreamID: 0, Offset: 0, Fin: false, Data: []byte("hello")}},
		},
	}
	_, delivered2, err := mux.IngestPacket(SealPacket(pkt2, secret), now.Add(5*time.Millisecond))
	if err != nil {
		t.Fatalf("IngestPacket(2) failed: %v", err)
	}
	if !bytes.Equal(delivered2[0], []byte("helloworld")) {
		t.Fatalf("expected full reassembled Stream 0 'helloworld', got %q", string(delivered2[0]))
	}

	// 3. RFC 9002 Congestion Controller & RTT Estimator
	cc := mux.Congestion()
	initialCwnd := cc.Stats().Cwnd
	cc.OnPacketSent(10, 1200, now)
	cc.OnPacketSent(11, 1200, now.Add(2*time.Millisecond))
	cc.OnAckReceived(AckFrame{
		LargestAcked: 11,
		AckDelay:     1 * time.Millisecond,
		Ranges:       []AckRange{{Smallest: 10, Largest: 11}},
	}, now.Add(22*time.Millisecond))
	st := cc.Stats()
	if st.Cwnd <= initialCwnd || st.SmoothedRTT <= 0 || st.PacketsAcked != 2 {
		t.Fatalf("unexpected congestion stats after ACK: %+v", st)
	}
	cc.OnPacketLost(12)
	if cc.Stats().Cwnd >= st.Cwnd {
		t.Fatalf("expected multiplicative decrease after packet loss")
	}

	// 4. 0-RTT Session Ticket anti-replay validation
	ticket := mux.Tickets().IssueTicket("tkt-100", "node-alpha", now, time.Minute)
	if err := mux.Tickets().ValidateZeroRTT(ticket, now.Add(10*time.Second)); err != nil {
		t.Fatalf("first 0-RTT validation failed: %v", err)
	}
	if err := mux.Tickets().ValidateZeroRTT(ticket, now.Add(11*time.Second)); err != ErrReplayDetected {
		t.Fatalf("expected ErrReplayDetected on replayed 0-RTT ticket, got %v", err)
	}
}
