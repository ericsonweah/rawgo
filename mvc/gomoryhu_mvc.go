package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/gomoryhu"
	"github.com/ericsonweah/rawgo/primitives/mesh"
)

// GomoryHuManager coordinates Gomory-Hu / Gusfield all-pairs minimum s-t cut tree construction in MVC.
type GomoryHuManager struct {
	mu         sync.RWMutex
	builds     int
	lastResult gomoryhu.CutTreeResult
	lastMesh   mesh.MeshGomoryHuBottleneckReport
}

func (a *App) configureGomoryHuIntegration() error {
	mgr := &GomoryHuManager{}
	res, err := gomoryhu.BuildGomoryHuTree(gomoryhu.CutTreeRequest{
		NumVertices: 6,
		Edges: []gomoryhu.Edge{
			{U: 0, V: 1, Capacity: 10},
			{U: 0, V: 2, Capacity: 8},
			{U: 1, V: 2, Capacity: 5},
			{U: 1, V: 3, Capacity: 4},
			{U: 2, V: 4, Capacity: 7},
			{U: 3, V: 4, Capacity: 6},
			{U: 3, V: 5, Capacity: 9},
			{U: 4, V: 5, Capacity: 11},
		},
	})
	if err != nil {
		return err
	}
	mgr.lastResult = res
	mgr.builds = 1
	if mRep, err := mesh.ComputeMeshAllPairsGomoryHuCuts([][]int64{
		{0, 10, 8, 0, 0, 0},
		{10, 0, 5, 4, 0, 0},
		{8, 5, 0, 0, 7, 0},
		{0, 4, 0, 0, 6, 9},
		{0, 0, 7, 6, 0, 11},
		{0, 0, 0, 9, 11, 0},
	}); err == nil {
		mgr.lastMesh = mRep
	}
	a.GomoryHu = mgr

	a.Router.Post("/api/gomoryhu/build", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gomoryhu.CutTreeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out, err := gomoryhu.BuildGomoryHuTree(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		mgr.mu.Lock()
		mgr.builds++
		mgr.lastResult = out
		mgr.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))

	a.Router.Get("/_rawgo/gomoryhu/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		defer mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":    "gomoryhu",
			"builds":       mgr.builds,
			"last_result":  mgr.lastResult,
			"mesh_summary": mgr.lastMesh,
		})
	}))

	return nil
}
