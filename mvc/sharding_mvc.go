package mvc

import (
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/discovery"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/sharding"
)

// ShardingManager integrates the standalone Bounded-Load Consistent Hashing,
// Rendezvous (HRW), and Jump Consistent Hash Engine (`primitives/sharding`) with `app.Discovery`.
type ShardingManager struct {
	app  *App
	ring *sharding.ConsistentRing
}

func (a *App) configureShardingIntegration() error {
	mgr := &ShardingManager{
		app:  a,
		ring: sharding.NewConsistentRing(64),
	}
	a.Sharding = mgr
	mgr.registerRoutes()
	return nil
}

// Ring returns the Bounded-Load ConsistentRing.
func (m *ShardingManager) Ring() *sharding.ConsistentRing {
	return m.ring
}

// SelectDiscoveryReplicas uses `discovery.SelectRendezvousInstances` to pick Top-K instances for shardKey.
func (m *ShardingManager) SelectDiscoveryReplicas(shardKey string, instances []string, topK int) []string {
	return discovery.SelectRendezvousInstances(shardKey, instances, topK)
}

func (m *ShardingManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/sharding/route", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Nodes      []string `json:"nodes"`
			Key        string   `json:"key"`
			NumericKey uint64   `json:"numeric_key"`
			Buckets    int32    `json:"buckets"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		for _, n := range req.Nodes {
			m.ring.AddNode(n)
		}
		primary := m.ring.Locate(req.Key)
		top2 := sharding.RendezvousTopK(req.Key, req.Nodes, 2)
		jumpBucket := sharding.JumpConsistentHash(req.NumericKey, req.Buckets)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"primary":     primary,
			"hrw_top2":    top2,
			"jump_bucket": jumpBucket,
		})
	})

	m.app.Router.Get("/_rawgo/sharding/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine": "rawgo-sharding-consistent-hrw-jump",
			"ready":  true,
		})
	})
}
