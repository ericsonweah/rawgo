package mesh

import "encoding/json"

// ActorMeshEnvelope is a standardized wire frame for carrying location-transparent actor messages
// inside ChaCha20-Poly1305 encrypted Mesh packets (`protocol = "actor"`).
type ActorMeshEnvelope struct {
	TargetNode string          `json:"target_node"`
	TargetID   string          `json:"target_id"`
	SenderNode string          `json:"sender_node,omitempty"`
	SenderID   string          `json:"sender_id,omitempty"`
	HighPri    bool            `json:"high_pri,omitempty"`
	Payload    json.RawMessage `json:"payload"`
}

// SealActorEnvelope encrypts and frames an ActorMeshEnvelope for peerID over the Noise mesh session.
func (n *Node) SealActorEnvelope(peerID string, env ActorMeshEnvelope) (Packet, error) {
	raw, err := json.Marshal(env)
	if err != nil {
		return Packet{}, err
	}
	return n.SealPacket(peerID, "actor", raw)
}

// OpenActorEnvelope decrypts and verifies a mesh Packet with protocol "actor" into an ActorMeshEnvelope.
func (n *Node) OpenActorEnvelope(pkt Packet) (ActorMeshEnvelope, error) {
	plaintext, err := n.OpenPacket(pkt)
	if err != nil {
		return ActorMeshEnvelope{}, err
	}
	var env ActorMeshEnvelope
	if err := json.Unmarshal(plaintext, &env); err != nil {
		return ActorMeshEnvelope{}, err
	}
	return env, nil
}
