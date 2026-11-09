package mesh

import (
	"encoding/json"
	"testing"
)

func TestMeshActorEnvelopeSealAndOpen(t *testing.T) {
	idA, _ := GeneratePeerIdentity("actor-node-a", "127.0.0.1:9701")
	idB, _ := GeneratePeerIdentity("actor-node-b", "127.0.0.1:9702")
	nodeA, _ := NewNode(Config{Identity: idA})
	nodeB, _ := NewNode(Config{Identity: idB})
	_ = nodeA.RegisterPeer(idB.PublicPeerInfo())
	_ = nodeB.RegisterPeer(idA.PublicPeerInfo())

	initMsg, _ := nodeA.InitiateHandshake("actor-node-b")
	respMsg, _, _ := nodeB.RespondHandshake(initMsg)
	_, _ = nodeA.FinalizeHandshake(respMsg)

	pkt, err := nodeA.SealActorEnvelope("actor-node-b", ActorMeshEnvelope{
		TargetNode: "actor-node-b",
		TargetID:   "grain:cart/u-9",
		SenderNode: "actor-node-a",
		SenderID:   "checkout-supervisor",
		Payload:    json.RawMessage(`{"op":"checkout"}`),
	})
	if err != nil {
		t.Fatalf("SealActorEnvelope failed: %v", err)
	}
	opened, err := nodeB.OpenActorEnvelope(pkt)
	if err != nil || opened.TargetID != "grain:cart/u-9" {
		t.Fatalf("OpenActorEnvelope failed: %+v err=%v", opened, err)
	}
}
