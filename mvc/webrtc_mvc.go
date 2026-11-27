package mvc

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/realtime"
	"github.com/ericsonweah/rawgo/primitives/webrtc"
)

// WebRTCManager integrates the standalone WebRTC DataChannel, STUN/ICE NAT Traversal,
// SDP Offer/Answer, and TURN-Style P2P Relay Engine (`primitives/webrtc`) with `app.Realtime` and `/ws/live`.
type WebRTCManager struct {
	app          *App
	Relay        *webrtc.RelayServer
	SignalingHub *realtime.WebRTCSignalingHub
}

func (a *App) configureWebRTCIntegration() error {
	mgr := &WebRTCManager{
		app:          a,
		Relay:        webrtc.NewRelayServer(34780),
		SignalingHub: realtime.NewWebRTCSignalingHub(),
	}
	a.WebRTC = mgr
	mgr.registerRoutes()
	return nil
}

func (m *WebRTCManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/webrtc/signal", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RoomID      string             `json:"room_id"`
			FromPeer    string             `json:"from_peer"`
			ToPeer      string             `json:"to_peer"`
			Kind        string             `json:"kind"`
			Description *webrtc.SessionDescription `json:"description,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		var sdpText string
		if req.Description != nil {
			sdpText = webrtc.FormatSDP(*req.Description)
		}
		env := m.SignalingHub.PublishSignal(realtime.WebRTCSignalEnvelope{
			RoomID:   req.RoomID,
			FromPeer: req.FromPeer,
			ToPeer:   req.ToPeer,
			Kind:     req.Kind,
			SDP:      sdpText,
		})
		m.app.PublishLiveEnvelope(context.Background(), "webrtc", "webrtc.signal", req.RoomID, env)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"envelope": env,
		})
	})

	m.app.Router.Post("/api/webrtc/relay", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PeerID  string `json:"peer_id"`
			Payload string `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		alloc := m.Relay.Allocate(req.PeerID, 10*time.Minute)
		frame := webrtc.DataChannelFrame{
			StreamID: 1,
			Sequence: 1,
			Payload:  []byte(req.Payload),
		}
		_ = m.Relay.SendFrame(alloc.AllocationID, frame)
		drained, _ := m.Relay.DrainFrames(alloc.AllocationID)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":             true,
			"allocation":     alloc,
			"relayed_frames": len(drained),
		})
	})

	m.app.Router.Get("/_rawgo/webrtc/status", func(w http.ResponseWriter, r *http.Request) {
		roomID := r.URL.Query().Get("room_id")
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"engine":  "rawgo-webrtc-stun-ice-turn",
			"signals": m.SignalingHub.RoomSignals(roomID, ""),
		})
	})
}
