package realtime

import (
	"strings"
	"sync"
	"time"
)

// WebRTCSignalEnvelope represents an SDP offer/answer or trickle ICE candidate exchanged in a realtime room.
type WebRTCSignalEnvelope struct {
	RoomID    string    `json:"room_id"`
	FromPeer  string    `json:"from_peer"`
	ToPeer    string    `json:"to_peer,omitempty"`
	Kind      string    `json:"kind"` // "offer", "answer", "candidate"
	SDP       string    `json:"sdp,omitempty"`
	Candidate string    `json:"candidate,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// WebRTCSignalingHub coordinates room-scoped SDP offer/answer and trickle ICE signaling logs.
type WebRTCSignalingHub struct {
	mu      sync.RWMutex
	signals map[string][]WebRTCSignalEnvelope // roomID -> signals
}

// NewWebRTCSignalingHub creates a new WebRTCSignalingHub.
func NewWebRTCSignalingHub() *WebRTCSignalingHub {
	return &WebRTCSignalingHub{
		signals: make(map[string][]WebRTCSignalEnvelope),
	}
}

// PublishSignal appends a WebRTCSignalEnvelope to roomID.
func (h *WebRTCSignalingHub) PublishSignal(env WebRTCSignalEnvelope) WebRTCSignalEnvelope {
	env.RoomID = strings.TrimSpace(env.RoomID)
	if env.Timestamp.IsZero() {
		env.Timestamp = time.Now().UTC()
	}
	h.mu.Lock()
	h.signals[env.RoomID] = append(h.signals[env.RoomID], env)
	h.mu.Unlock()
	return env
}

// RoomSignals returns all signaling envelopes recorded for roomID (optionally filtered for targetPeer).
func (h *WebRTCSignalingHub) RoomSignals(roomID, targetPeer string) []WebRTCSignalEnvelope {
	h.mu.RLock()
	defer h.mu.RUnlock()
	list := h.signals[strings.TrimSpace(roomID)]
	targetPeer = strings.TrimSpace(targetPeer)
	var out []WebRTCSignalEnvelope
	for _, s := range list {
		if targetPeer == "" || s.ToPeer == "" || s.ToPeer == targetPeer {
			out = append(out, s)
		}
	}
	return out
}
