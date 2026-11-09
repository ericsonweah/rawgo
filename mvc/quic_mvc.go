package mvc

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"time"

	rawhttp "rawgo.local/primitives/http"
	"rawgo.local/primitives/quic"
	rawudp "rawgo.local/primitives/udp"
)

// QUICManager integrates the standalone QUIC/HTTP3-Style Multiplexed Stream Transport,
// RFC 9002 Congestion Controller, and 0-RTT Session Ticket Engine (`primitives/quic`) with `primitives/udp`.
type QUICManager struct {
	app      *App
	secret   []byte
	mux      *quic.Multiplexer
	udpDemux *rawudp.QUICStreamDemuxer
}

func (a *App) configureQUICIntegration() error {
	secret := []byte("rawgo-mvc-quic-default-secret-32")
	mgr := &QUICManager{
		app:      a,
		secret:   secret,
		mux:      quic.NewMultiplexer(secret, 1200),
		udpDemux: rawudp.NewQUICStreamDemuxer(),
	}
	a.QUIC = mgr
	mgr.registerRoutes()
	return nil
}

// Multiplexer returns the underlying QUIC Multiplexer.
func (m *QUICManager) Multiplexer() *quic.Multiplexer {
	return m.mux
}

// UDPDemuxer returns the companion UDP QUIC stream demultiplexer.
func (m *QUICManager) UDPDemuxer() *rawudp.QUICStreamDemuxer {
	return m.udpDemux
}

// SealStreamPacket builds and encrypts a QUIC packet carrying a StreamFrame.
func (m *QUICManager) SealStreamPacket(pktNum, streamID, offset uint64, fin bool, payload []byte) []byte {
	pkt := quic.Packet{
		Header: quic.PacketHeader{
			Type:         quic.PacketTypeOneRTT,
			DestConnID:   0x9000,
			SrcConnID:    0x9001,
			PacketNumber: pktNum,
		},
		Frames: []quic.Frame{
			{
				Type: quic.FrameTypeStream,
				Stream: &quic.StreamFrame{
					StreamID: streamID,
					Offset:   offset,
					Fin:      fin,
					Data:     payload,
				},
			},
		},
	}
	raw := quic.SealPacket(pkt, m.secret)
	m.mux.Congestion().OnPacketSent(pktNum, len(raw), time.Now())
	return raw
}

func (m *QUICManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/quic/ingest", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PacketBase64 string `json:"packet_base64"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		raw, err := base64.StdEncoding.DecodeString(req.PacketBase64)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		now := time.Now()
		pkt, delivered, err := m.mux.IngestPacket(raw, now)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		m.mux.Congestion().OnAckReceived(quic.AckFrame{
			LargestAcked: pkt.Header.PacketNumber,
			AckDelay:     time.Millisecond,
			Ranges:       []quic.AckRange{{Smallest: pkt.Header.PacketNumber, Largest: pkt.Header.PacketNumber}},
		}, now.Add(5*time.Millisecond))

		streamsOut := make(map[uint64]string, len(delivered))
		for sid, data := range delivered {
			streamsOut[sid] = string(data)
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"packet_number": pkt.Header.PacketNumber,
			"streams":       streamsOut,
			"congestion":    m.mux.Congestion().Stats(),
		})
	})

	m.app.Router.Get("/_rawgo/quic/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine":     "rawgo-quic-http3-mux",
			"congestion": m.mux.Congestion().Stats(),
		})
	})
}
