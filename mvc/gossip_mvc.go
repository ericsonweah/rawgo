package mvc

import (
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/gossip"
	"github.com/ericsonweah/rawgo/primitives/mesh"
)

// GossipManager integrates primitives/gossip (SWIM, Phi-Accrual, Merkle Anti-Entropy) and primitives/mesh into MVC.
type GossipManager struct {
	Detector    *gossip.PhiAccrualDetector
	Node        *gossip.SWIMNode
	Store       *gossip.AntiEntropyStore
	MeshMonitor *mesh.MeshGossipMonitor
}

func (app *App) configureGossipIntegration() error {
	mgr := &GossipManager{
		Detector:    gossip.NewPhiAccrualDetector(24, 10.0),
		Node:        gossip.NewSWIMNode("mvc-node-1", "127.0.0.1:7946", 3),
		Store:       gossip.NewAntiEntropyStore("mvc-node-1"),
		MeshMonitor: mesh.NewMeshGossipMonitor(5.0, 9.0),
	}
	app.Gossip = mgr

	app.Router.Post("/api/gossip/sync", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PeerID       string              `json:"peer_id"`
			HeartbeatsMs []int64             `json:"heartbeats_ms"`
			EvaluateAtMs int64               `json:"evaluate_at_ms"`
			Entries      []gossip.StateEntry `json:"entries"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for _, ts := range req.HeartbeatsMs {
			mgr.Detector.RecordHeartbeat(req.PeerID, ts)
			mgr.MeshMonitor.RecordPeerHeartbeat(req.PeerID, ts, 1)
		}
		phi := mgr.Detector.Phi(req.PeerID, req.EvaluateAtMs)
		meshHealth := mgr.MeshMonitor.EvaluatePeer(req.PeerID, req.EvaluateAtMs)
		merged := mgr.Store.Merge(req.Entries)
		digest := mgr.Store.ComputeDigest()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"peer_id":        req.PeerID,
			"phi":            phi,
			"mesh_health":    meshHealth,
			"merged_entries": merged,
			"merkle_root":    digest.RootHash,
		})
	}))

	app.Router.Get("/_rawgo/gossip/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":      "rawgo-gossip",
			"members":     mgr.Node.Members(),
			"merkle_root": mgr.Store.ComputeDigest().RootHash,
		})
	}))

	return nil
}
