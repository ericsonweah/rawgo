package main

import (
	"fmt"
	"time"

	"rawgo.local/primitives/quic"
)

func runDemo() (string, int, error) {
	secret := []byte("rawgo-quic-secret-key-0123456789")
	mux := quic.NewMultiplexer(secret, 1200)
	now := time.Now()

	pkt := quic.Packet{
		Header: quic.PacketHeader{
			Type:         quic.PacketTypeOneRTT,
			DestConnID:   0x1001,
			SrcConnID:    0x2002,
			PacketNumber: 1,
		},
		Frames: []quic.Frame{
			{
				Type: quic.FrameTypeStream,
				Stream: &quic.StreamFrame{
					StreamID: 0,
					Offset:   0,
					Fin:      true,
					Data:     []byte("HTTP/3-over-QUIC"),
				},
			},
		},
	}
	raw := quic.SealPacket(pkt, secret)
	mux.Congestion().OnPacketSent(1, len(raw), now)
	mux.Congestion().OnAckReceived(quic.AckFrame{
		LargestAcked: 1,
		AckDelay:     500 * time.Microsecond,
		Ranges:       []quic.AckRange{{Smallest: 1, Largest: 1}},
	}, now.Add(12*time.Millisecond))

	_, delivered, err := mux.IngestPacket(raw, now)
	if err != nil {
		return "", 0, err
	}
	return string(delivered[0]), mux.Congestion().Stats().Cwnd, nil
}

func main() {
	msg, cwnd, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("quic-showcase msg=%s cwnd=%d\n", msg, cwnd)
}
