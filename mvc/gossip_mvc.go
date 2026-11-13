package mvc

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/gossip"
	"github.com/ericsonweah/rawgo/primitives/mesh"
)

// GossipManager integrates primitives/gossip v0.2.0 (UDP RGS1 SWIM membership + PING-REQ relays,
// Hayashibara Phi-Accrual, incremental dirty-bucket Merkle Anti-Entropy + TCP RGST1 sync) and primitives/mesh into MVC.
type GossipManager struct {
	mu          sync.RWMutex
	Detector    *gossip.PhiAccrualDetector
	Node        *gossip.SWIMNode
	Store       *gossip.AntiEntropyStore
	Agent       *gossip.ClusterAgent
	MeshMonitor *mesh.MeshGossipMonitor
}

func (app *App) configureGossipIntegration() error {
	mgr := &GossipManager{
		Detector: gossip.NewPhiAccrualDetector(24, 10.0),
		Node:     gossip.NewSWIMNode("mvc-node-1", "127.0.0.1:7946", 3),
		Store: gossip.NewAntiEntropyStoreWithOptions("mvc-node-1", gossip.AntiEntropyOptions{
			MaxEntries:    100_000,
			MaxKeyBytes:   1024,
			MaxValueBytes: 64 << 10,
		}),
		MeshMonitor: mesh.NewMeshGossipMonitor(5.0, 9.0),
	}
	app.Gossip = mgr

	app.Router.Post("/api/gossip/sync", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PeerID       string              `json:"peer_id"`
			HeartbeatsMs []int64             `json:"heartbeats_ms"`
			EvaluateAtMs int64               `json:"evaluate_at_ms"`
			Entries      []gossip.StateEntry `json:"entries"`
			DeleteKeys   []string            `json:"delete_keys"`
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
		deleted := 0
		for _, k := range req.DeleteKeys {
			if mgr.Store.Delete(k, req.EvaluateAtMs*1_000_000) {
				deleted++
			}
		}
		digest := mgr.Store.ComputeDigest()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"peer_id":         req.PeerID,
			"phi":             phi,
			"mesh_health":     meshHealth,
			"merged_entries":  merged,
			"deleted_entries": deleted,
			"live_entries":    mgr.Store.Len(),
			"tombstone_count": mgr.Store.TombstoneCount(),
			"merkle_root":     digest.RootHash,
		})
	}))

	app.Router.Get("/_rawgo/gossip/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mgr.mu.RLock()
		ag := mgr.Agent
		mgr.mu.RUnlock()

		resp := map[string]any{
			"engine":          "rawgo-gossip",
			"version":         "v0.2.0",
			"members":         mgr.Node.Members(),
			"live_entries":    mgr.Store.Len(),
			"tombstone_count": mgr.Store.TombstoneCount(),
			"merkle_root":     mgr.Store.ComputeDigest().RootHash,
		}
		if ag != nil {
			resp["udp_addr"] = ag.UDPAddr()
			resp["tcp_addr"] = ag.TCPAddr()
			resp["agent_stats"] = ag.Stats()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))

	return nil
}

// StartClusterAgent starts a live UDP ("RGS1") + TCP ("RGST1") SWIM/Anti-Entropy ClusterAgent owned by MVC.
func (gm *GossipManager) StartClusterAgent(ctx context.Context, cfg gossip.ClusterConfig) (*gossip.ClusterAgent, error) {
	ag, err := gossip.NewClusterAgent(cfg)
	if err != nil {
		return nil, err
	}
	if err := ag.Start(ctx); err != nil {
		return nil, err
	}
	gm.mu.Lock()
	old := gm.Agent
	gm.Agent = ag
	gm.Node = ag.SWIM()
	gm.Detector = ag.Detector()
	gm.Store = ag.Store()
	gm.mu.Unlock()
	if old != nil {
		_ = old.Shutdown(ctx)
	}
	return ag, nil
}

// Close shuts down any running ClusterAgent managed by GossipManager.
func (gm *GossipManager) Close(ctx context.Context) error {
	if gm == nil {
		return nil
	}
	gm.mu.Lock()
	ag := gm.Agent
	gm.Agent = nil
	gm.mu.Unlock()
	if ag != nil {
		return ag.Shutdown(ctx)
	}
	return nil
}
