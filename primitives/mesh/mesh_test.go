package mesh

import (
	"bytes"
	"errors"
	"testing"
)

func TestMeshNoiseHandshakeChaChaPolyFramingReplayBitmapKeyRotationAndMutualTLS(t *testing.T) {
	idA, err := GeneratePeerIdentity("node-alpha", "127.0.0.1:9101")
	if err != nil {
		t.Fatalf("GeneratePeerIdentity(node-alpha) failed: %v", err)
	}
	idB, err := GeneratePeerIdentity("node-beta", "127.0.0.1:9102")
	if err != nil {
		t.Fatalf("GeneratePeerIdentity(node-beta) failed: %v", err)
	}

	nodeA, err := NewNode(Config{Identity: idA, RekeyAfterMessages: 3})
	if err != nil {
		t.Fatalf("NewNode(nodeA) failed: %v", err)
	}
	nodeB, err := NewNode(Config{Identity: idB, RekeyAfterMessages: 3})
	if err != nil {
		t.Fatalf("NewNode(nodeB) failed: %v", err)
	}

	// Register trusted peer identities
	if err := nodeA.RegisterPeer(idB.PublicPeerInfo()); err != nil {
		t.Fatalf("nodeA.RegisterPeer failed: %v", err)
	}
	if err := nodeB.RegisterPeer(idA.PublicPeerInfo()); err != nil {
		t.Fatalf("nodeB.RegisterPeer failed: %v", err)
	}

	// 1. Perform mutual Noise-IK handshake
	initMsg, err := nodeA.InitiateHandshake("node-beta")
	if err != nil {
		t.Fatalf("InitiateHandshake failed: %v", err)
	}
	respMsg, sessB, err := nodeB.RespondHandshake(initMsg)
	if err != nil {
		t.Fatalf("RespondHandshake failed: %v", err)
	}
	sessA, err := nodeA.FinalizeHandshake(respMsg)
	if err != nil {
		t.Fatalf("FinalizeHandshake failed: %v", err)
	}
	if sessA.SessionID != sessB.SessionID {
		t.Fatalf("session ID mismatch: %s vs %s", sessA.SessionID, sessB.SessionID)
	}

	// 2. Multiprotocol packet sealing, binary wire encoding, and opening
	for _, proto := range []string{"raft", "cluster", "http", "ws", "tcp", "udp"} {
		payload := []byte("encrypted-mesh-payload-over-" + proto)
		pkt, err := nodeA.SealPacket("node-beta", proto, payload)
		if err != nil {
			t.Fatalf("SealPacket(%s) failed: %v", proto, err)
		}
		wire := EncodePacket(pkt)
		decoded, err := DecodePacket(wire)
		if err != nil {
			t.Fatalf("DecodePacket(%s) failed: %v", proto, err)
		}
		opened, err := nodeB.OpenPacket(decoded)
		if err != nil || !bytes.Equal(opened, payload) {
			t.Fatalf("OpenPacket(%s) failed: got=%q err=%v", proto, string(opened), err)
		}
	}

	// Verify automatic session key rotation occurred because RekeyAfterMessages=3 and 6 messages were sent!
	sessionsA := nodeA.Sessions()
	if len(sessionsA) != 1 || sessionsA[0].KeyEpoch < 2 {
		t.Fatalf("expected automatic key rotation to advance KeyEpoch >= 2, got %+v", sessionsA)
	}

	// 3. Anti-replay sliding window verification
	pktReplay, err := nodeB.SealPacket("node-alpha", "raft", []byte("append-entries-1"))
	if err != nil {
		t.Fatalf("nodeB.SealPacket failed: %v", err)
	}
	if _, err := nodeA.OpenPacket(pktReplay); err != nil {
		t.Fatalf("first OpenPacket failed: %v", err)
	}
	if _, err := nodeA.OpenPacket(pktReplay); !errors.Is(err, ErrReplayDetected) {
		t.Fatalf("expected ErrReplayDetected on duplicate packet counter, got %v", err)
	}

	// 4. Tamper resistance check
	pktTampered, err := nodeB.SealPacket("node-alpha", "raft", []byte("append-entries-2"))
	if err != nil {
		t.Fatalf("nodeB.SealPacket failed: %v", err)
	}
	pktTampered.Ciphertext[0] ^= 0xff
	if _, err := nodeA.OpenPacket(pktTampered); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("expected ErrAuthFailed on tampered ciphertext, got %v", err)
	}

	// 5. Mutual-TLS TLS 1.3 config generation check
	tlsCfg, err := nodeA.NewMutualTLSConfig()
	if err != nil || tlsCfg == nil || len(tlsCfg.Certificates) != 1 {
		t.Fatalf("NewMutualTLSConfig failed: %v", err)
	}
}
