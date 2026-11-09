package live

import "testing"

func TestCRDTLiveChannelTracker(t *testing.T) {
	tracker := NewCRDTLiveChannelTracker()
	env := tracker.PublishConvergenceFrame(CRDTLiveEnvelope{
		DocID:       "doc:board",
		FromNodeID:  "node-a",
		VectorClock: map[string]uint64{"node-a": 3},
		State:       map[string]any{"title": "Sprint Board", "counter": 3},
	})
	if env.Channel != "crdt:doc:board" || env.MerkleDigest == "" {
		t.Fatalf("unexpected envelope: %+v", env)
	}
	latest, ok := tracker.LatestDocumentEnvelope("doc:board")
	if !ok || latest.MerkleDigest != env.MerkleDigest {
		t.Fatalf("LatestDocumentEnvelope mismatch: %+v", latest)
	}
}
