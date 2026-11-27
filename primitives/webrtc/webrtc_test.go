package webrtc

import (
	"bytes"
	"testing"
	"time"
)

func TestSTUNCodecICECandidatesSDPAndTURNDataChannelRelay(t *testing.T) {
	// 1. RFC 5389 STUN Binding Request & XOR-MAPPED-ADDRESS Success Response
	txID := [12]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	reqBytes := EncodeSTUNBindingRequest(txID)
	parsedReq, err := DecodeSTUNMessage(reqBytes)
	if err != nil {
		t.Fatalf("DecodeSTUNMessage request: %v", err)
	}
	if parsedReq.Type != STUNBindingRequest || !parsedReq.FingerprintOK || parsedReq.TransactionID != txID {
		t.Fatalf("unexpected parsed STUN request: %+v", parsedReq)
	}

	respBytes, err := EncodeSTUNBindingSuccess(txID, "203.0.113.45", 54321)
	if err != nil {
		t.Fatalf("EncodeSTUNBindingSuccess: %v", err)
	}
	parsedResp, err := DecodeSTUNMessage(respBytes)
	if err != nil {
		t.Fatalf("DecodeSTUNMessage response: %v", err)
	}
	if parsedResp.Type != STUNBindingSuccess || !parsedResp.FingerprintOK ||
		parsedResp.MappedIP != "203.0.113.45" || parsedResp.MappedPort != 54321 {
		t.Fatalf("unexpected STUN XOR-MAPPED-ADDRESS decode: %+v", parsedResp)
	}

	// 2. RFC 8445 ICE Candidate & Pair Priority Checklist
	hostPrio := ComputeCandidatePriority(CandidateHost, 65535, 1)
	srflxPrio := ComputeCandidatePriority(CandidateSrflx, 65535, 1)
	relayPrio := ComputeCandidatePriority(CandidateRelay, 65535, 1)
	if !(hostPrio > srflxPrio && srflxPrio > relayPrio) {
		t.Fatalf("expected host > srflx > relay priority, got %d, %d, %d", hostPrio, srflxPrio, relayPrio)
	}

	localCands := []Candidate{
		{Foundation: "1", Component: 1, Protocol: "udp", Priority: relayPrio, Address: "198.51.100.1", Port: 34781, Type: CandidateRelay},
		{Foundation: "2", Component: 1, Protocol: "udp", Priority: hostPrio, Address: "192.168.1.10", Port: 50001, Type: CandidateHost},
	}
	remoteCands := []Candidate{
		{Foundation: "1", Component: 1, Protocol: "udp", Priority: srflxPrio, Address: "203.0.113.45", Port: 54321, Type: CandidateSrflx},
	}
	pairs := FormCandidatePairs(localCands, remoteCands, true)
	if len(pairs) != 2 || !pairs[0].Nominated || pairs[0].Local.Type != CandidateHost {
		t.Fatalf("expected host-srflx pair to be nominated first, got %+v", pairs)
	}

	// 3. SDP Offer/Answer Round-Trip
	offer := SessionDescription{
		Type:        "offer",
		SessionID:   "990011",
		ICEUfrag:    "ufragA",
		ICEPwd:      "secretPwdA12345678901234",
		Fingerprint: "sha-256 AA:BB:CC:DD",
		SCTPPort:    5000,
		Candidates:  localCands,
	}
	rawSDP := FormatSDP(offer)
	parsedOffer, err := ParseSDP("offer", rawSDP)
	if err != nil {
		t.Fatalf("ParseSDP failed: %v", err)
	}
	if parsedOffer.ICEUfrag != "ufragA" || len(parsedOffer.Candidates) != 2 {
		t.Fatalf("unexpected parsed SDP: %+v", parsedOffer)
	}

	// 4. DataChannel Frame & TURN Relay Server
	relay := NewRelayServer(34780)
	allocB := relay.Allocate("peer-b", 5*time.Minute)
	frame := DataChannelFrame{
		StreamID: 1,
		IsBinary: false,
		Sequence: 42,
		Payload:  []byte("hello-p2p-datachannel"),
	}
	wire := EncodeDataChannelFrame(frame)
	decodedFrame, err := DecodeDataChannelFrame(wire)
	if err != nil || !bytes.Equal(decodedFrame.Payload, frame.Payload) || decodedFrame.Sequence != 42 {
		t.Fatalf("DecodeDataChannelFrame failed: %+v err=%v", decodedFrame, err)
	}
	if err := relay.SendFrame(allocB.AllocationID, decodedFrame); err != nil {
		t.Fatalf("relay.SendFrame: %v", err)
	}
	drained, err := relay.DrainFrames(allocB.AllocationID)
	if err != nil || len(drained) != 1 || string(drained[0].Payload) != "hello-p2p-datachannel" {
		t.Fatalf("relay.DrainFrames failed: %+v err=%v", drained, err)
	}
}
