package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/mesh"
)

// RunMeshShowcase demonstrates standalone WireGuard-style Noise mutual handshake,
// ChaCha20-Poly1305 multiprotocol packet framing, anti-replay sliding bitmap, and key rotation.
func RunMeshShowcase() (string, error) {
	id1, err := mesh.GeneratePeerIdentity("edge-1", "127.0.0.1:9401")
	if err != nil {
		return "", err
	}
	id2, err := mesh.GeneratePeerIdentity("edge-2", "127.0.0.1:9402")
	if err != nil {
		return "", err
	}
	n1, err := mesh.NewNode(mesh.Config{Identity: id1, RekeyAfterMessages: 2})
	if err != nil {
		return "", err
	}
	n2, err := mesh.NewNode(mesh.Config{Identity: id2, RekeyAfterMessages: 2})
	if err != nil {
		return "", err
	}
	_ = n1.RegisterPeer(id2.PublicPeerInfo())
	_ = n2.RegisterPeer(id1.PublicPeerInfo())

	initMsg, err := n1.InitiateHandshake("edge-2")
	if err != nil {
		return "", err
	}
	respMsg, _, err := n2.RespondHandshake(initMsg)
	if err != nil {
		return "", err
	}
	sess1, err := n1.FinalizeHandshake(respMsg)
	if err != nil {
		return "", err
	}

	pkt, err := n1.SealPacket("edge-2", "raft", []byte("replicate-log-idx-99"))
	if err != nil {
		return "", err
	}
	pt, err := n2.OpenPacket(pkt)
	if err != nil {
		return "", err
	}
	epoch, err := n1.RotateSessionKeys("edge-2")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("session=%s payload=%s epoch=%d", sess1.SessionID, string(pt), epoch), nil
}

func main() {
	summary, err := RunMeshShowcase()
	if err != nil {
		panic(err)
	}
	fmt.Println(summary)
}
