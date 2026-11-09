package rawudp

import "testing"

func TestQUICStreamDemuxerOverUDP(t *testing.T) {
	demux := NewQUICStreamDemuxer()

	// Stream 1 arrives out of order (offset 4 first), while Stream 2 arrives at offset 0.
	_, out1, err := demux.PushChunk(EncodeQUICStreamChunk(QUICStreamChunk{
		StreamID: 1,
		Offset:   4,
		Fin:      true,
		Data:     []byte("stream1"),
	}))
	if err != nil || len(out1) != 0 {
		t.Fatalf("expected Stream 1 held for gap, got (%q, %v)", string(out1), err)
	}

	sid2, out2, err := demux.PushChunk(EncodeQUICStreamChunk(QUICStreamChunk{
		StreamID: 2,
		Offset:   0,
		Fin:      true,
		Data:     []byte("independent-stream2"),
	}))
	if err != nil || sid2 != 2 || string(out2) != "independent-stream2" {
		t.Fatalf("expected Stream 2 delivered without HoL blocking, got (%d, %q, %v)", sid2, string(out2), err)
	}

	sid1, out1Complete, err := demux.PushChunk(EncodeQUICStreamChunk(QUICStreamChunk{
		StreamID: 1,
		Offset:   0,
		Fin:      false,
		Data:     []byte("udp-"),
	}))
	if err != nil || sid1 != 1 || string(out1Complete) != "udp-stream1" {
		t.Fatalf("expected reassembled Stream 1 'udp-stream1', got (%d, %q, %v)", sid1, string(out1Complete), err)
	}
}
