package mvc

import (
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"sync"
	"time"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/quic"
	rawudp "github.com/ericsonweah/rawgo/primitives/udp"
)

// QUICManager integrates the standalone IETF RFC 9000/9001 TLS 1.3 QUIC UDP Transport,
// RFC 9114 HTTP/3 Server & Client, RFC 9297 WebTransport, RFC 9002 Congestion Controller,
// and 0-RTT Session Ticket Engine (`primitives/quic` v0.2.0) with `primitives/udp` and `mvc.App`.
type QUICManager struct {
	app      *App
	secret   []byte
	mux      *quic.Multiplexer
	udpDemux *rawudp.QUICStreamDemuxer

	mu    sync.Mutex
	h3Srv *quic.HTTP3Server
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

// StartHTTP3Server binds an RFC 9114 HTTP/3 over TLS 1.3 QUIC UDP server serving m.app.Handler()
// (and optional RFC 9297 WebTransport datagrams) and returns the bound UDP host:port.
func (m *QUICManager) StartHTTP3Server(addr string, tlsCfg *tls.Config, enableDatagrams bool) (string, error) {
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	pc, err := net.ListenPacket("udp", addr)
	if err != nil {
		return "", err
	}
	srv := quic.NewHTTP3Server(m.app, tlsCfg)
	if err := srv.StartPacketConn(pc, enableDatagrams); err != nil {
		_ = pc.Close()
		return "", err
	}
	m.mu.Lock()
	prev := m.h3Srv
	m.h3Srv = srv
	m.mu.Unlock()
	if prev != nil {
		_ = prev.Close()
	}
	return srv.Addr().String(), nil
}

// HTTP3Addr returns the bound UDP address of the active HTTP/3 server, or "" if inactive.
func (m *QUICManager) HTTP3Addr() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.h3Srv == nil || m.h3Srv.Addr() == nil {
		return ""
	}
	return m.h3Srv.Addr().String()
}

// StopHTTP3Server closes the active HTTP/3 QUIC listener if started.
func (m *QUICManager) StopHTTP3Server() error {
	m.mu.Lock()
	srv := m.h3Srv
	m.h3Srv = nil
	m.mu.Unlock()
	if srv != nil {
		return srv.Close()
	}
	return nil
}

// NewHTTP3Client returns a standard *http.Client + *quic.HTTP3Transport configured for HTTP/3 over TLS 1.3 QUIC.
func (m *QUICManager) NewHTTP3Client(tlsCfg *tls.Config) (*http.Client, *quic.HTTP3Transport) {
	tr := quic.NewHTTP3Transport(tlsCfg)
	return &http.Client{Transport: tr, Timeout: 5 * time.Second}, tr
}

// MountWebTransport registers an RFC 9297 WebTransport Extended-CONNECT session endpoint on m.app.Router.
func (m *QUICManager) MountWebTransport(pattern string, handler func(*quic.WebTransportSession, *http.Request)) {
	if m == nil || m.app == nil || m.app.Router == nil || handler == nil {
		return
	}
	m.app.Router.Handle(http.MethodConnect, pattern, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess, err := quic.UpgradeWebTransport(w, r)
		if err != nil {
			return
		}
		handler(sess, r)
	}))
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

	m.app.Router.Get("/_rawgo/quic/status", func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine":                         "rawgo-quic-http3-tls13",
			"version":                        quic.Version,
			"connection_migration_supported": true,
			"zero_rtt_anti_replay_supported": true,
			"datagrams_supported":            true,
			"http3_addr":                     m.HTTP3Addr(),
			"congestion":                     m.mux.Congestion().Stats(),
			"rfc_support":                    []string{"RFC 9000", "RFC 9001", "RFC 9002", "RFC 9114", "RFC 9204", "RFC 9221", "RFC 9297"},
		})
	})
}
