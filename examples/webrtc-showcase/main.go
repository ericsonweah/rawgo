package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/webrtc"
)

func runDemo() (string, uint16, int, error) {
	txID := [12]byte{9, 8, 7, 6, 5, 4, 3, 2, 1, 0, 1, 2}
	pkt, err := webrtc.EncodeSTUNBindingSuccess(txID, "198.51.100.42", 49152)
	if err != nil {
		return "", 0, 0, err
	}
	msg, err := webrtc.DecodeSTUNMessage(pkt)
	if err != nil {
		return "", 0, 0, err
	}
	sdp := webrtc.FormatSDP(webrtc.SessionDescription{
		Type:     "offer",
		ICEUfrag: "demoUfrag",
		ICEPwd:   "demoPassword123456789012",
		Candidates: []webrtc.Candidate{
			{Foundation: "1", Component: 1, Protocol: "udp", Priority: webrtc.ComputeCandidatePriority(webrtc.CandidateHost, 65535, 1), Address: msg.MappedIP, Port: int(msg.MappedPort), Type: webrtc.CandidateSrflx},
		},
	})
	parsed, err := webrtc.ParseSDP("offer", sdp)
	if err != nil {
		return "", 0, 0, err
	}
	return msg.MappedIP, msg.MappedPort, len(parsed.Candidates), nil
}

func main() {
	ip, port, cands, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("STUN=%s:%d Candidates=%d\n", ip, port, cands)
}
