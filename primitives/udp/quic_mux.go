package rawudp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"sort"
	"sync"
)

// Origin: RawGo QUIC Stream Multiplexer over UDP (synchronized with primitives/quic).
// Maintains standalone independence of primitives/udp while allowing UDP Server/Client
// routes to multiplex head-of-line-free streams inside UDP datagrams.

// QUICStreamChunk represents an ordered byte slice belonging to a logical stream ID.
type QUICStreamChunk struct {
	StreamID uint64
	Offset   uint64
	Fin      bool
	Data     []byte
}

// EncodeQUICStreamChunk serializes a QUICStreamChunk into a compact binary frame.
func EncodeQUICStreamChunk(c QUICStreamChunk) []byte {
	out := make([]byte, 1+8+8+4+len(c.Data))
	if c.Fin {
		out[0] = 1
	}
	binary.BigEndian.PutUint64(out[1:9], c.StreamID)
	binary.BigEndian.PutUint64(out[9:17], c.Offset)
	binary.BigEndian.PutUint32(out[17:21], uint32(len(c.Data)))
	copy(out[21:], c.Data)
	return out
}

// DecodeQUICStreamChunk parses a QUICStreamChunk from raw datagram payload bytes.
func DecodeQUICStreamChunk(raw []byte) (QUICStreamChunk, error) {
	if len(raw) < 21 {
		return QUICStreamChunk{}, errors.New("rawudp: truncated QUIC stream chunk")
	}
	dlen := int(binary.BigEndian.Uint32(raw[17:21]))
	if 21+dlen > len(raw) {
		return QUICStreamChunk{}, errors.New("rawudp: truncated QUIC stream data")
	}
	cp := make([]byte, dlen)
	copy(cp, raw[21:21+dlen])
	return QUICStreamChunk{
		Fin:      raw[0] == 1,
		StreamID: binary.BigEndian.Uint64(raw[1:9]),
		Offset:   binary.BigEndian.Uint64(raw[9:17]),
		Data:     cp,
	}, nil
}

type udpStreamAssembler struct {
	nextOffset uint64
	ready      bytes.Buffer
	pending    []QUICStreamChunk
}

// QUICStreamDemuxer reassembles out-of-order stream chunks arriving over a rawudp Server or Client without head-of-line blocking across streams.
type QUICStreamDemuxer struct {
	mu      sync.Mutex
	streams map[uint64]*udpStreamAssembler
}

// NewQUICStreamDemuxer creates a head-of-line-free UDP stream demultiplexer.
func NewQUICStreamDemuxer() *QUICStreamDemuxer {
	return &QUICStreamDemuxer{
		streams: make(map[uint64]*udpStreamAssembler),
	}
}

// PushChunk ingests an encoded QUICStreamChunk and returns the streamID and any newly contiguous bytes for that stream.
func (d *QUICStreamDemuxer) PushChunk(raw []byte) (uint64, []byte, error) {
	chunk, err := DecodeQUICStreamChunk(raw)
	if err != nil {
		return 0, nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	st := d.streams[chunk.StreamID]
	if st == nil {
		st = &udpStreamAssembler{}
		d.streams[chunk.StreamID] = st
	}
	end := chunk.Offset + uint64(len(chunk.Data))
	if end > st.nextOffset {
		st.pending = append(st.pending, chunk)
		sort.Slice(st.pending, func(i, j int) bool { return st.pending[i].Offset < st.pending[j].Offset })
		for len(st.pending) > 0 {
			first := st.pending[0]
			if first.Offset > st.nextOffset {
				break
			}
			st.pending = st.pending[1:]
			fEnd := first.Offset + uint64(len(first.Data))
			if fEnd <= st.nextOffset {
				continue
			}
			start := st.nextOffset - first.Offset
			st.ready.Write(first.Data[start:])
			st.nextOffset = fEnd
		}
	}
	out := make([]byte, st.ready.Len())
	_, _ = st.ready.Read(out)
	return chunk.StreamID, out, nil
}
