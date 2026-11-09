package realtime

import "testing"

func TestWebRTCSignalingHub(t *testing.T) {
	hub := NewWebRTCSignalingHub()
	hub.PublishSignal(WebRTCSignalEnvelope{
		RoomID:   "room-1",
		FromPeer: "peer-a",
		ToPeer:   "peer-b",
		Kind:     "offer",
		SDP:      "v=0\r\n",
	})
	sigs := hub.RoomSignals("room-1", "peer-b")
	if len(sigs) != 1 || sigs[0].FromPeer != "peer-a" || sigs[0].Kind != "offer" {
		t.Fatalf("unexpected RoomSignals: %+v", sigs)
	}
}
